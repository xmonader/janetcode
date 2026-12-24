// Package usagehist totals what saved sessions spent, per day and per
// month, for /stats history. A session log can be tens of megabytes of
// tool output around a few hundred bytes of usage, so each file is read
// once, line by line, decoding only the lines that carry what is counted;
// the per-file result is cached by (path, size, mtime), so a second run
// reads only the sessions that changed since.
package usagehist

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/fsutil"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// MaxFiles bounds how many session files one run looks at, newest first
// (ids start with their creation time). A directory with more is rare; the
// bound keeps the worst case a few seconds rather than unbounded.
const MaxFiles = 3000

// maxLine is the longest session line the reader accepts, the ceiling
// session.Open uses: one tool result can be enormous.
// A variable so a test can shrink it.
var maxLine = 64 * 1024 * 1024

const cacheVersion = 2

// ModelDay is one model's spend in one day. Usage is every token; Reported
// is the summed price providers sent with their responses, and Unreported
// the tokens of calls that sent none, which are the only ones that need a
// price table (and so are the only estimated ones). Bands splits
// Unreported by prompt size, because a model priced by prompt size bills
// each call at the tier its own prompt falls in, and a sum cannot say how
// many calls were large.
type ModelDay struct {
	Usage      llm.Usage
	Reported   float64
	Unreported llm.Usage
	Bands      map[int]*Band `json:"bands,omitempty"`
}

// Band is the unreported usage of the calls whose prompt falls between
// one edge and the next.
type Band struct {
	Calls int
	Usage llm.Usage
}

// bandEdges are the prompt sizes (tokens) calls are grouped under: the
// tier boundaries LiteLLM's table uses (32k to 512k, and the million
// contexts). A log is read once and cached before any price is known, so
// the boundaries cannot come from the price; a tier boundary that is not
// on this list is priced at the average call of the band it cuts (see
// unreportedCost). Ascending. A call over the last edge is in bandOver.
var bandEdges = []int{32_000, 64_000, 100_000, 128_000, 200_000, 256_000, 272_000, 512_000, 1_000_000}

const bandOver = 1 << 30

func bandOf(promptTokens int) int {
	for _, e := range bandEdges {
		if promptTokens <= e {
			return e
		}
	}
	return bandOver
}

// bandRange is the smallest and largest prompt a call in band can have.
func bandRange(band int) (lo, hi int) {
	prev := 0
	for _, e := range bandEdges {
		if e == band {
			return prev + 1, e
		}
		prev = e
	}
	return prev + 1, bandOver
}

func (md *ModelDay) band(key int) *Band {
	if md.Bands == nil {
		md.Bands = map[int]*Band{}
	}
	b := md.Bands[key]
	if b == nil {
		b = &Band{}
		md.Bands[key] = b
	}
	return b
}

func (md *ModelDay) add(u llm.Usage) {
	md.Usage.Add(u)
	if u.CostUSD > 0 {
		md.Reported += u.CostUSD
		return
	}
	md.Unreported.Add(u)
	b := md.band(bandOf(u.PromptTokens()))
	b.Calls++
	b.Usage.Add(u)
}

func (md *ModelDay) merge(o *ModelDay) {
	md.Usage.Add(o.Usage)
	md.Reported += o.Reported
	md.Unreported.Add(o.Unreported)
	for k, ob := range o.Bands {
		b := md.band(k)
		b.Calls += ob.Calls
		b.Usage.Add(ob.Usage)
	}
}

// unreportedCost prices the calls that carried no provider figure. A
// tiered price is applied band by band: exact when no tier boundary falls
// inside a band, else the band is priced at its average call.
func (md *ModelDay) unreportedCost(p *llm.Price) (float64, bool) {
	if p == nil || len(p.Tiers) == 0 || len(md.Bands) == 0 {
		return md.Unreported.Cost(p)
	}
	var usd float64
	for key, b := range md.Bands {
		lo, hi := bandRange(key)
		var c float64
		var ok bool
		if sameRates(p.ForPrompt(lo), p.ForPrompt(hi)) {
			c, ok = b.Usage.Cost(p.ForPrompt(hi))
		} else {
			c, ok = b.Usage.AveragedCost(p, b.Calls)
		}
		if !ok {
			return 0, false
		}
		usd += c
	}
	return usd, true
}

// sameRates is whether two flat prices bill identically.
func sameRates(a, b *llm.Price) bool {
	return a.Input == b.Input && a.Output == b.Output && a.CacheRead == b.CacheRead && a.CacheWrite == b.CacheWrite
}

// DayAgg is what one session did on one local calendar day.
type DayAgg struct {
	Turns    int
	Messages int // prompts and steering the user sent
	Models   map[string]*ModelDay
}

// FileAgg is one session file's contribution, valid while Size and MTime
// still match the file.
type FileAgg struct {
	Size  int64
	MTime int64 // unix nanoseconds
	ID    string
	Cwd   string
	Days  map[string]*DayAgg
	// Partial says the scan stopped before the end of the file (a line
	// past maxLine, or a read error), so the totals are a lower bound.
	// Such a result is reported but never cached: the next run reads the
	// file again instead of trusting a truncated total for ever.
	Partial bool `json:"-"`
}

// line is the part of a session line the totals need. Everything else,
// the message bodies above all, is skipped by the decoder.
type line struct {
	Type string `json:"type"`
	Meta *struct {
		ID    string `json:"id"`
		Cwd   string `json:"cwd"`
		Model string `json:"model"`
	} `json:"meta"`
	At    time.Time  `json:"at"`
	T     string     `json:"t"`
	Usage *llm.Usage `json:"usage"`
	Model string     `json:"model"`
}

// Markers that say a line is worth decoding. Checking bytes first means
// the lines that are most of a log's size (tool output, requests with the
// whole system prompt) are never parsed.
var wanted = [][]byte{
	[]byte(`"t":"` + session.TypeAssistant + `"`),
	[]byte(`"t":"` + session.TypeUsage + `"`),
	[]byte(`"t":"` + session.TypeTurnStart + `"`),
	[]byte(`"t":"` + session.TypeUserMessage + `"`),
}

func worthDecoding(b []byte) bool {
	for _, w := range wanted {
		if bytes.Contains(b, w) {
			return true
		}
	}
	return false
}

// ScanFile totals one session file. A torn final line (a crash mid-write)
// is ignored, as session.Open ignores it. A scan that ends on an error,
// such as a line longer than maxLine, returns what it counted with
// Partial set.
func ScanFile(path string) (FileAgg, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileAgg{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return FileAgg{}, err
	}
	agg := FileAgg{Size: st.Size(), MTime: st.ModTime().UnixNano(), Days: map[string]*DayAgg{}}
	sessionModel := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	for sc.Scan() {
		b := sc.Bytes()
		isMeta := bytes.HasPrefix(b, []byte(`{"type":"meta"`))
		if !isMeta && !worthDecoding(b) {
			continue
		}
		var l line
		if err := json.Unmarshal(b, &l); err != nil {
			continue
		}
		if isMeta && l.Meta != nil {
			agg.ID, agg.Cwd, sessionModel = l.Meta.ID, l.Meta.Cwd, l.Meta.Model
			continue
		}
		if l.At.IsZero() {
			continue
		}
		day := agg.day(l.At.Local().Format("2006-01-02"))
		switch l.T {
		case session.TypeTurnStart:
			day.Turns++
		case session.TypeUserMessage:
			day.Messages++
		case session.TypeAssistant, session.TypeUsage:
			if l.Usage == nil {
				continue
			}
			model := l.Model
			if model == "" {
				model = sessionModel
			}
			md := day.Models[model]
			if md == nil {
				md = &ModelDay{}
				day.Models[model] = md
			}
			md.add(*l.Usage)
		}
	}
	if sc.Err() != nil {
		agg.Partial = true
	}
	return agg, nil
}

func (a *FileAgg) day(key string) *DayAgg {
	d := a.Days[key]
	if d == nil {
		d = &DayAgg{Models: map[string]*ModelDay{}}
		a.Days[key] = d
	}
	return d
}

// Bucket is the total of one day or month.
type Bucket struct {
	Key      string // "2026-10-05" or "2026-10"
	Sessions int
	Turns    int
	Messages int
	Usage    llm.Usage
	Models   map[string]*ModelDay
}

func (b *Bucket) add(d *DayAgg) {
	b.Turns += d.Turns
	b.Messages += d.Messages
	for m, md := range d.Models {
		have := b.Models[m]
		if have == nil {
			have = &ModelDay{}
			b.Models[m] = have
		}
		have.merge(md)
		b.Usage.Add(md.Usage)
	}
}

// Cost is a bucket's spend. Estimated is true when part of USD came from a
// price table rather than from what the provider reported; Unpriced is true
// when some tokens have neither, so USD is a floor.
type Cost struct {
	USD       float64
	Estimated bool
	Unpriced  bool
}

// Cost prices the bucket. price answers for a model, nil when unknown.
func (b Bucket) Cost(price func(model string) *llm.Price) Cost {
	var c Cost
	for model, md := range b.Models {
		c.USD += md.Reported
		u := md.Unreported
		if u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens == 0 {
			continue
		}
		var p *llm.Price
		if price != nil {
			p = price(model)
		}
		usd, ok := md.unreportedCost(p)
		if !ok {
			c.Unpriced = true
			continue
		}
		c.USD += usd
		c.Estimated = true
	}
	return c
}

// Report is the history of a set of sessions.
type Report struct {
	Days    []Bucket // the last DayWindow days that had activity, newest first
	Months  []Bucket // the last MonthWindow months, newest first
	Files   int      // session files counted
	Scanned int      // of those, files read afresh (the rest came from the cache)
	Partial bool     // the run was cut short (time, or MaxFiles)
}

const (
	DayWindow   = 14
	MonthWindow = 12
)

type cacheFile struct {
	Version int                `json:"v"`
	TZ      string             `json:"tz"`
	Files   map[string]FileAgg `json:"files"`
}

func loadCache(path string) map[string]FileAgg {
	if path == "" {
		return map[string]FileAgg{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]FileAgg{}
	}
	var c cacheFile
	// A cache that does not parse, or was built for another version or
	// time zone (days are local dates), is simply rebuilt.
	if json.Unmarshal(data, &c) != nil || c.Version != cacheVersion || c.TZ != tzName() || c.Files == nil {
		return map[string]FileAgg{}
	}
	return c.Files
}

func tzName() string {
	name, off := time.Now().Zone()
	return name + "/" + time.Duration(off*int(time.Second)).String()
}

func saveCache(path string, files map[string]FileAgg) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(cacheFile{Version: cacheVersion, TZ: tzName(), Files: files})
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// Load reads every session in dir (only those whose working directory is
// cwd when cwd is not empty), using and refreshing the cache at cachePath
// (empty disables it). now fixes "today" for the day window. It stops
// early when ctx ends and reports what it had as Partial.
func Load(ctx context.Context, dir, cwd, cachePath string, now time.Time) (Report, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Report{}, nil
	}
	if err != nil {
		return Report{}, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jsonl") && !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	var rep Report
	if len(names) > MaxFiles {
		names, rep.Partial = names[:MaxFiles], true
	}
	cache := loadCache(cachePath)
	fresh := make(map[string]FileAgg, len(names))
	dirty := false
	var aggs []FileAgg
	for _, n := range names {
		if ctx.Err() != nil {
			rep.Partial = true
			break
		}
		path := filepath.Join(dir, n)
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		agg, ok := cache[path]
		if !ok || agg.Size != st.Size() || agg.MTime != st.ModTime().UnixNano() {
			if agg, err = ScanFile(path); err != nil {
				continue
			}
			rep.Scanned++
			dirty = true
		}
		if agg.Partial {
			// Counted, but not remembered, and the report says it is a
			// lower bound.
			rep.Partial = true
		} else {
			fresh[path] = agg
		}
		if cwd == "" || session.SameDir(agg.Cwd, cwd) {
			aggs = append(aggs, agg)
		}
	}
	// A partial run keeps cache entries it did not reach; a full one
	// drops the entries of files that no longer exist.
	if rep.Partial {
		for p, a := range cache {
			if _, ok := fresh[p]; !ok {
				fresh[p] = a
			}
		}
	} else if len(fresh) != len(cache) {
		dirty = true
	}
	if dirty {
		// Best effort: a read-only cache dir only costs the next run a
		// rescan.
		_ = saveCache(cachePath, fresh)
	}
	rep.Files = len(aggs)
	rep.Days, rep.Months = buckets(aggs, now)
	return rep, nil
}

func buckets(aggs []FileAgg, now time.Time) (days, months []Bucket) {
	byDay := map[string]*Bucket{}
	byMonth := map[string]*Bucket{}
	get := func(m map[string]*Bucket, key string) *Bucket {
		b := m[key]
		if b == nil {
			b = &Bucket{Key: key, Models: map[string]*ModelDay{}}
			m[key] = b
		}
		return b
	}
	for _, a := range aggs {
		seenMonth := map[string]bool{}
		for day, d := range a.Days {
			get(byDay, day).add(d)
			get(byDay, day).Sessions++
			month := day[:7]
			get(byMonth, month).add(d)
			if !seenMonth[month] {
				seenMonth[month] = true
				get(byMonth, month).Sessions++
			}
		}
	}
	oldest := now.AddDate(0, 0, -(DayWindow - 1)).Format("2006-01-02")
	for k, b := range byDay {
		if k >= oldest && k <= now.Format("2006-01-02") {
			days = append(days, *b)
		}
	}
	for _, b := range byMonth {
		months = append(months, *b)
	}
	newestFirst := func(s []Bucket) {
		sort.Slice(s, func(i, j int) bool { return s[i].Key > s[j].Key })
	}
	newestFirst(days)
	newestFirst(months)
	if len(months) > MonthWindow {
		months = months[:MonthWindow]
	}
	return days, months
}
