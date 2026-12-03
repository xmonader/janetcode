package agent

import (
	"math"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

func tieredPrice() *llm.Price {
	return &llm.Price{
		Input: 0.4, Output: 1.6, CacheRead: 0.08,
		Tiers: []llm.PriceTier{
			{MaxPrompt: 256_000, Input: 0.4, Output: 1.6, CacheRead: 0.08},
			{MaxPrompt: 1_000_000, Input: 1.2, Output: 4.8, CacheRead: 0.24},
		},
	}
}

// A tier is chosen by one call's prompt, so three 100k calls and one 300k
// call, which total the same tokens, cost different amounts. The session
// total has to be the sum of per-call prices, not the total priced once.
func TestSessionCostPricesTieredModelsPerCall(t *testing.T) {
	a := &Agent{}
	a.UpdateSettings(func(s *Settings) { s.Model = "qwen3.7-plus"; s.Price = tieredPrice() })
	a.Prices = func(string) *llm.Price { return tieredPrice() }

	a.addUsage("qwen3.7-plus", llm.Usage{InputTokens: 100_000, OutputTokens: 1000})                           // low tier
	a.addUsage("qwen3.7-plus", llm.Usage{InputTokens: 100_000, CacheReadTokens: 200_000, OutputTokens: 1000}) // high tier

	want := (0.1*0.4 + 0.001*1.6) + (0.1*1.2 + 0.2*0.24 + 0.001*4.8)
	usd, source, unpriced, known := a.SessionCost()
	if !known || len(unpriced) != 0 || source != "list price" {
		t.Fatalf("cost = %v %q unpriced=%v known=%v", usd, source, unpriced, known)
	}
	if math.Abs(usd-want) > 1e-9 {
		t.Fatalf("cost = %v, want %v (each call at its own tier)", usd, want)
	}
	// Pricing the total once would pick the high tier for both calls.
	total, _ := a.UsageSnapshot().CallCost(tieredPrice())
	if math.Abs(total-want) < 1e-6 {
		t.Fatalf("the test cannot tell per-call from total pricing: %v", total)
	}
	if note := a.CostNote(); !strings.Contains(note, "list price") {
		t.Fatalf("a table cost must say it is the list-price estimate: %q", note)
	}
	if out := FormatUsageByModel(a.UsageByModel(), a.PriceOf, nil); !strings.Contains(out, "est.") {
		t.Fatalf("per-model row lost its estimate marker:\n%s", out)
	}
}

// A provider that reports a cost is still believed over any table, and a
// flat price keeps pricing the total exactly as it always did.
func TestTieredPricingLeavesReportedAndFlatCostsAlone(t *testing.T) {
	a := &Agent{}
	a.Prices = func(string) *llm.Price { return tieredPrice() }
	a.addUsage("m", llm.Usage{InputTokens: 300_000, CostUSD: 0.5})
	if usd, source, _, _ := a.SessionCost(); usd != 0.5 || source != "reported" {
		t.Fatalf("reported cost = %v %q", usd, source)
	}

	f := &Agent{}
	f.Prices = func(string) *llm.Price { return &llm.Price{Input: 10, Output: 30} }
	f.addUsage("m", llm.Usage{InputTokens: 300_000, OutputTokens: 1_000_000})
	if usd, _, _, _ := f.SessionCost(); math.Abs(usd-33) > 1e-9 {
		t.Fatalf("flat cost = %v, want 33", usd)
	}
}

// A resumed session rebuilds its totals from the log through the same
// accounting, so the per-call split must come back with it.
func TestTieredCostSurvivesRestore(t *testing.T) {
	a := &Agent{}
	a.Prices = func(string) *llm.Price { return tieredPrice() }
	low, high := llm.Usage{InputTokens: 100_000}, llm.Usage{InputTokens: 300_000}
	a.restoreUsage([]session.Event{
		{Type: session.TypeUsage, Model: "m", Usage: &low},
		{Type: session.TypeUsage, Model: "m", Usage: &high},
	})
	usd, _, _, known := a.SessionCost()
	if want := 0.1*0.4 + 0.3*1.2; !known || math.Abs(usd-want) > 1e-9 {
		t.Fatalf("restored cost = %v, want %v", usd, want)
	}
}

// A dry run's estimate is priced from its own calls, one tier per call:
// the call before the dry run is left out, and a 100k and a 300k call
// are not priced as two 200k ones.
func TestDryRunEstimatePricesTieredCallsPerCall(t *testing.T) {
	a := &Agent{}
	a.UpdateSettings(func(s *Settings) { s.Model = "qwen3.7-plus"; s.Price = tieredPrice() })
	a.Prices = func(string) *llm.Price { return tieredPrice() }
	a.addUsage("qwen3.7-plus", llm.Usage{InputTokens: 900_000}) // before the dry run
	a.SetDryRun(true)
	a.addUsage("qwen3.7-plus", llm.Usage{InputTokens: 100_000, OutputTokens: 1000})
	a.addUsage("qwen3.7-plus", llm.Usage{InputTokens: 300_000, OutputTokens: 1000})

	want := (0.1*0.4 + 0.001*1.6) + (0.3*1.2 + 0.001*4.8)
	e := a.DryRunPlan().Estimate
	if e.SpentCalls != 2 || !e.SpentKnown || e.CostSource != "list price" || math.Abs(e.SpentUSD-want) > 1e-9 {
		t.Fatalf("estimate = %+v, want $%v over 2 calls", e, want)
	}
	// Averaged, both calls would sit at 200k, in the cheap tier.
	avg := (0.4*0.4 + 0.002*1.6)
	if math.Abs(avg-want) < 1e-6 {
		t.Fatal("the test cannot tell per-call from averaged pricing")
	}
}

// Calls recorded before a price was known leave no per-call figure. The
// total is then priced at the tier an average call falls in, not at the
// first tier: two 200k calls cost the cheap rate, two 300k calls do not.
func TestModelUsageWithoutTierFiguresPricesAtTheAverageCall(t *testing.T) {
	p := tieredPrice()
	small := ModelUsage{Model: "m", Calls: 2, Usage: llm.Usage{InputTokens: 400_000}}
	big := ModelUsage{Model: "m", Calls: 2, Usage: llm.Usage{InputTokens: 600_000}}
	if got, _ := small.Cost(p); math.Abs(got-0.4*0.4) > 1e-9 {
		t.Fatalf("small = %v, want the first tier", got)
	}
	if got, _ := big.Cost(p); math.Abs(got-0.6*1.2) > 1e-9 {
		t.Fatalf("big = %v, want the second tier", got)
	}
}
