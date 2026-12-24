package agent

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/offpeak"
	"github.com/xmonader/janetcode/internal/rates"
	"github.com/xmonader/janetcode/internal/session"
)

// dsFake is a fake provider that says it calls DeepSeek and marks its
// replies the way the real ones do.
type dsFake struct{ *fake }

func (f dsFake) Endpoint() string { return "https://api.deepseek.com/v1" }

func (f dsFake) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	r, err := f.fake.Stream(ctx, req, emit)
	if r != nil {
		r.Usage.MarkOffPeak(f.Endpoint(), "deepseek-v4-pro")
	}
	return r, err
}

func atHour(t *testing.T, day, hour int) {
	old := offpeak.Now
	offpeak.Now = func() time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { offpeak.Now = old })
}

func proPrice(t *testing.T) *llm.Price {
	tb, err := rates.Parse([]byte(`{"deepseek-v4-pro":{"input_cost_per_token":1.32e-06,"output_cost_per_token":3.96e-06}}`))
	if err != nil {
		t.Fatal(err)
	}
	return tb.PriceFor("deepseek-v4-pro")
}

// A ceiling is measured at what the calls cost: the same three calls stop a
// run at the peak rate and finish under it off-peak.
func TestBudgetCountsTheRateOfTheHour(t *testing.T) {
	for _, c := range []struct {
		hour int
		stop bool
		cost string
	}{{9, true, "$7.92"}, {10, false, "$5.94"}} {
		atHour(t, 24, c.hour)
		reply := func(id string) *llm.Response {
			r := toolCall(id, "read_file", `{"path":"a.txt"}`)
			r.Usage = llm.Usage{OutputTokens: 1e6}
			return r
		}
		last := text("done")
		last.Usage = llm.Usage{OutputTokens: 1e6}
		f := &fake{responses: []*llm.Response{reply("1"), reply("2"), last}}
		a, _ := newAgent(t, f, nil)
		a.Provider, a.Model, a.Price = dsFake{f}, "deepseek-v4-pro", proPrice(t)
		a.MaxCostUSD = 7
		_, emit := collect()
		err := a.Run(context.Background(), "go", emit)
		if errors.Is(err, ErrBudget) != c.stop {
			t.Fatalf("%d:00: err = %v", c.hour, err)
		}
		if label, _ := a.CostLabel(); label != c.cost+" est." {
			t.Errorf("%d:00: cost %q, want %s", c.hour, label, c.cost)
		}
	}
}

// A session is priced by when its calls ran, not by when it is read.
func TestAResumedSessionKeepsItsRates(t *testing.T) {
	atHour(t, 26, 9) // Saturday
	u := llm.Usage{OutputTokens: 1e6}
	u.MarkOffPeak("https://api.deepseek.com/v1", "deepseek-v4-pro")
	atHour(t, 28, 9) // Monday, peak
	f := &fake{}
	a, _ := newAgent(t, f, nil)
	a.Model, a.Price = "deepseek-v4-pro", proPrice(t)
	a.restoreUsage([]session.Event{{Type: session.TypeUsage, Usage: &u, Model: "deepseek-v4-pro"}})
	if usd, _, _, _ := a.SessionCost(); math.Abs(usd-1.98) > 1e-9 {
		t.Errorf("cost = %v, want the off-peak 1.98", usd)
	}
}

func TestCostNoteSaysWhenThePeakRateApplies(t *testing.T) {
	f := &fake{}
	a, _ := newAgent(t, f, nil)
	a.Provider, a.Model, a.Price = dsFake{f}, "deepseek-v4-pro", proPrice(t)
	atHour(t, 24, 7)
	want := "peak rate now, until " + time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC).Local().Format("15:04")
	if note := a.CostNote(); !strings.Contains(note, want) {
		t.Errorf("at peak: %q", note)
	}
	atHour(t, 24, 12)
	if note := a.CostNote(); strings.Contains(note, "peak rate") {
		t.Errorf("off-peak: %q", note)
	}
	atHour(t, 24, 7)
	a.Price = &llm.Price{Input: 1} // the user's own rate
	if note := a.CostNote(); strings.Contains(note, "peak rate") {
		t.Errorf("written rate: %q", note)
	}
}

// The warning before an uncached re-send quotes the rate of the hour too.
func TestCacheNoticeQuotesTheRateOfTheHour(t *testing.T) {
	for hour, want := range map[int]string{9: "$0.106)", 12: "$0.053)"} {
		atHour(t, 24, hour)
		a, _ := newAgent(t, &fake{}, nil)
		a.Provider, a.Model, a.Price = dsFake{&fake{}}, "deepseek-v4-pro", proPrice(t)
		a.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, strings.Repeat("word ", 80_000))}
		at := time.Now()
		a.noteCacheUse(a.Provider, a.Model, "", llm.Usage{InputTokens: 10_000, CacheReadTokens: 70_000}, at)
		if got := a.CacheNotice(at.Add(2 * time.Hour)); !strings.Contains(got, want) {
			t.Errorf("%02d:00 UTC: %q lacks %q", hour, got, want)
		}
	}
}
