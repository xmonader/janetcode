// Package rates prices models from LiteLLM's public rate table, the same
// table ccusage prices against, so cost estimates work for any model the
// user connects without a "prices" entry in the config file. An explicit
// entry still wins; this is the fallback.
package rates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/fsutil"
	"github.com/xmonader/janetcode/internal/llm"
)

// URL is where the raw rate table LiteLLM publishes is fetched from. It
// is a variable rather than a constant so a test can point the refresh
// at a local server instead of the network.
var URL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// TTL is how long a cached table is used before a refresh is attempted.
const TTL = 24 * time.Hour

// maxBytes bounds the download; the table is about a megabyte.
const maxBytes = 16 << 20

// Entry is one model's rates, per token, as LiteLLM records them.
type Entry struct {
	Input      float64 `json:"input_cost_per_token"`
	Output     float64 `json:"output_cost_per_token"`
	CacheWrite float64 `json:"cache_creation_input_token_cost"`

	// CacheReadRaw is the cache-read rate as written, nil when the entry
	// names none. CacheRead is what settle makes of it (see cacheRead).
	CacheReadRaw *float64 `json:"cache_read_input_token_cost"`
	CacheRead    float64  `json:"-"`

	// MaxInput is the model's context window, zero when the entry names
	// none that can be read.
	MaxInput tokenCount `json:"max_input_tokens"`

	// TieredRaw is the "tiered_pricing" list as written. It is kept raw
	// and decoded apart from the flat rates so that one malformed tier
	// costs only the tiers, never the entry or the whole table.
	TieredRaw json.RawMessage `json:"tiered_pricing,omitempty"`
	// Tiers are the decoded, validated tiers (per million tokens): from
	// "tiered_pricing" for an entry with no flat rate of its own, else from
	// the flat rates and the "_above_<N>k_tokens" ones beside them.
	Tiers []llm.PriceTier `json:"-"`

	// LongPrompt is allocated by the decoder only for an entry that has
	// such rates; settle turns it into Tiers and drops it.
	*LongPrompt
}

// tokenCount is a token limit. Anything but a sane positive number reads
// as zero (unknown) instead of failing, so a bad limit never costs the
// entry its price.
type tokenCount int

func (n *tokenCount) UnmarshalJSON(b []byte) error {
	if f, err := strconv.ParseFloat(string(b), 64); err == nil && f >= 1 && f <= math.MaxInt32 {
		*n = tokenCount(f)
	}
	return nil
}

// cacheRead is the rate for cached input. An entry that names none says
// nothing about it, which is not the same as free, so it is priced as
// ordinary input: an upper bound, as for the built-in prices.
func cacheRead(named *float64, input float64) float64 {
	if named == nil {
		return input
	}
	return *named
}

// settle decides whether e is a priced model. An entry with a flat rate is
// kept as is. One with only tiered pricing takes its rates from the tiers,
// when they are sound; otherwise it is dropped like any unpriced model.
func (e *Entry) settle() bool {
	raw := e.TieredRaw
	e.TieredRaw = nil
	long := e.LongPrompt
	e.LongPrompt = nil
	if e.Input != 0 || e.Output != 0 {
		e.CacheRead = cacheRead(e.CacheReadRaw, e.Input)
		e.Tiers = long.tiers(*e)
		return true
	}
	tiers := parseTiers(raw)
	if len(tiers) == 0 {
		return false
	}
	e.Tiers = tiers
	e.Input, e.Output = tiers[0].Input/1e6, tiers[0].Output/1e6
	e.CacheRead, e.CacheWrite = tiers[0].CacheRead/1e6, tiers[0].CacheWrite/1e6
	return true
}

// parseTiers reads LiteLLM's tiered_pricing list. Tiers are all-or-
// nothing: a gap or overlap, a non-finite or negative number, or a tier
// with no input and output rate would make the choice of tier a guess, so
// any such tier discards the list and the model stays unpriced rather
// than priced wrongly. Ranges are token counts, [lo, hi], contiguous
// from zero.
func parseTiers(raw json.RawMessage) []llm.PriceTier {
	if len(raw) == 0 {
		return nil
	}
	var in []struct {
		Input      float64   `json:"input_cost_per_token"`
		Output     float64   `json:"output_cost_per_token"`
		CacheRead  *float64  `json:"cache_read_input_token_cost"`
		CacheWrite float64   `json:"cache_creation_input_token_cost"`
		Range      []float64 `json:"range"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in) == 0 {
		return nil
	}
	for _, t := range in {
		if len(t.Range) != 2 {
			return nil
		}
	}
	sort.Slice(in, func(i, j int) bool { return in[i].Range[0] < in[j].Range[0] })
	ok := func(f float64) bool { return f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) }
	out := make([]llm.PriceTier, 0, len(in))
	next := 0.0
	for _, t := range in {
		read := cacheRead(t.CacheRead, t.Input)
		if !ok(t.Range[0]) || !ok(t.Range[1]) || t.Range[0] != next || t.Range[1] <= t.Range[0] ||
			t.Range[1] > math.MaxInt32 || !ok(t.Input) || !ok(t.Output) || !ok(read) || !ok(t.CacheWrite) ||
			(t.Input == 0 && t.Output == 0) {
			return nil
		}
		next = t.Range[1]
		out = append(out, llm.PriceTier{MaxPrompt: int(t.Range[1]), Input: t.Input * 1e6, Output: t.Output * 1e6, CacheRead: read * 1e6, CacheWrite: t.CacheWrite * 1e6})
	}
	return out
}

// Table is the parsed rate table.
type Table struct {
	Models map[string]Entry
	// Windows are the context windows, for unpriced models too.
	Windows   map[string]int
	FetchedAt time.Time
}

// CachePath is where the table is kept under the config directory.
func CachePath(cfgDir string) string { return filepath.Join(cfgDir, "model-rates.json") }

// Parse reads the table's JSON. Entries that are not model records (the
// file carries a "sample_spec" key) are skipped, as are models without
// an input or output rate.
func Parse(data []byte) (*Table, error) {
	// Decoding straight into Entry rather than into json.RawMessage and
	// then decoding each value again halves the work: 43.7ms → 19.4ms on
	// the 2.3 MB table, 33,834 → 10,107 allocations. It is all-or-
	// nothing, though — one entry that types a rate as a string fails the
	// whole file — so a failure falls back to the per-entry decode, which
	// drops only the entry it cannot read.
	var direct map[string]Entry
	if err := json.Unmarshal(data, &direct); err == nil {
		t := &Table{Models: make(map[string]Entry, len(direct)), Windows: make(map[string]int, len(direct))}
		for name, e := range direct {
			if name == "sample_spec" {
				continue
			}
			t.addWindow(name, e.MaxInput)
			if !e.settle() {
				continue
			}
			t.Models[strings.ToLower(name)] = e
		}
		if len(t.Models) == 0 {
			return nil, errors.New("no models in the rate table")
		}
		return t, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	t := &Table{Models: make(map[string]Entry, len(raw)), Windows: make(map[string]int, len(raw))}
	for name, v := range raw {
		if name == "sample_spec" {
			continue
		}
		var e Entry
		if json.Unmarshal(v, &e) != nil {
			continue
		}
		t.addWindow(name, e.MaxInput)
		if !e.settle() {
			continue
		}
		t.Models[strings.ToLower(name)] = e
	}
	if len(t.Models) == 0 {
		return nil, errors.New("no models in the rate table")
	}
	return t, nil
}

// addWindow records name's window. Keys that differ only in case keep
// the smaller one.
func (t *Table) addWindow(name string, n tokenCount) {
	key := strings.ToLower(name)
	if old, ok := t.Windows[key]; n > 0 && (!ok || int(n) < old) {
		t.Windows[key] = int(n)
	}
}

// Load reads the cached table, whatever its age. It returns nil when there
// is none; Fresh says whether a refresh is due.
func Load(cfgDir string) *Table {
	p := CachePath(cfgDir)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	t, err := Parse(data)
	if err != nil {
		return nil
	}
	if st, err := os.Stat(p); err == nil {
		t.FetchedAt = st.ModTime()
	}
	return t
}

// Lazy is a table that has not been read yet. Reading and parsing the
// cached LiteLLM table costs about 20ms of the 2.3 MB file, which is
// most of janetcode's startup and is paid by every run whether or not a
// price is ever asked for — `--inspect`, `--version`, a headless one-
// liner. LoadLazy starts that work in the background instead, so
// startup pays a goroutine and only the first PriceFor waits.
type Lazy struct {
	ready chan struct{}
	table *Table
}

// LoadLazy returns a table that reads itself in the background. The
// returned value is never nil: a missing or corrupt cache yields a table
// that prices nothing, which is what a nil *Table did.
func LoadLazy(cfgDir string) *Lazy {
	l := &Lazy{ready: make(chan struct{})}
	go func() {
		defer close(l.ready)
		l.table = Load(cfgDir)
	}()
	return l
}

// Table blocks until the background read has finished and returns what it
// found, or nil.
func (l *Lazy) Table() *Table {
	if l == nil {
		return nil
	}
	<-l.ready
	return l.table
}

// PriceFor satisfies the interface config.Config holds the table behind.
func (l *Lazy) PriceFor(model string) *llm.Price { return l.Table().PriceFor(model) }

// WindowFor is the context window the table records for model, or 0.
func (l *Lazy) WindowFor(model string) int { return l.Table().WindowFor(model) }

// Fresh reports whether the cached table is younger than TTL.
func Fresh(cfgDir string) bool {
	st, err := os.Stat(CachePath(cfgDir))
	return err == nil && time.Since(st.ModTime()) < TTL
}

// Refresh downloads the table and writes it to the cache. It is meant to
// run in the background at startup; a failure leaves the old cache.
func Refresh(ctx context.Context, cfgDir string) (*Table, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rate table: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, err
	}
	t, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(CachePath(cfgDir), data, 0o600); err != nil {
		return nil, err
	}
	t.FetchedAt = time.Now()
	return t, nil
}

// tableNames are the keys model may be listed under. Providers name the
// same model differently — "qwen/qwen3.7-plus" through OpenRouter,
// "qwen3.7-plus" at the vendor — so a lookup tries the name as given
// (exact), then stripped of its own prefix and under LiteLLM's provider
// prefixes (loose), which may land on another vendor's deployment.
func tableNames(model string) (exact, loose []string) {
	m := strings.ToLower(strings.TrimSpace(model))
	exact = []string{m, "openrouter/" + m}
	if i := strings.LastIndex(m, "/"); i >= 0 {
		base := m[i+1:]
		loose = []string{base, "openrouter/" + base}
		for _, pre := range []string{"anthropic/", "openai/", "gemini/", "deepseek/", "mistral/", "xai/", "groq/", "dashscope/", "moonshot/", "zhipu/"} {
			loose = append(loose, pre+base)
		}
	}
	return exact, loose
}

// WindowFor finds a model's context window, or 0. An exact name is
// believed; among loose matches the smallest wins, since a window larger
// than the served model's overflows it.
func (t *Table) WindowFor(model string) int {
	if t == nil || model == "" {
		return 0
	}
	exact, loose := tableNames(model)
	for _, c := range exact {
		if n := t.Windows[c]; n > 0 {
			return n
		}
	}
	least := 0
	for _, c := range loose {
		if n := t.Windows[c]; n > 0 && (least == 0 || n < least) {
			least = n
		}
	}
	return least
}

// PriceFor finds a model's rates, per million tokens, under the names
// tableNames gives, the first priced one winning.
func (t *Table) PriceFor(model string) *llm.Price {
	if t == nil || model == "" {
		return nil
	}
	exact, loose := tableNames(model)
	for _, c := range append(exact, loose...) {
		if e, ok := t.Models[c]; ok {
			return &llm.Price{
				Input:      e.Input * 1e6,
				Output:     e.Output * 1e6,
				CacheRead:  e.CacheRead * 1e6,
				CacheWrite: e.CacheWrite * 1e6,
				Tiers:      e.Tiers,
				// The table lists peak rates. Only a call a provider
				// marked off-peak is charged less for it.
				TimeOfDay: true,
			}
		}
	}
	return nil
}
