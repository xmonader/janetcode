package rates

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The qwen3.7-plus entry as LiteLLM writes it: tiers only, no flat rate.
const tieredSample = `{
 "dashscope/qwen3.7-plus": {"tiered_pricing": [
  {"cache_read_input_token_cost": 8e-08, "input_cost_per_token": 4e-07, "output_cost_per_token": 1.6e-06, "range": [0, 256000.0]},
  {"cache_read_input_token_cost": 2.4e-07, "input_cost_per_token": 1.2e-06, "output_cost_per_token": 4.8e-06, "range": [256000.0, 1000000.0]}]},
 "both/flat-and-tiers": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "tiered_pricing": [
  {"input_cost_per_token": 9e-06, "output_cost_per_token": 9e-06, "range": [0, 10]}]}
}`

func TestTieredEntryIsPricedPerCall(t *testing.T) {
	tb, err := Parse([]byte(tieredSample))
	if err != nil {
		t.Fatal(err)
	}
	p := tb.PriceFor("dashscope/qwen3.7-plus")
	if p == nil || len(p.Tiers) != 2 {
		t.Fatalf("tiered model not priced with 2 tiers: %+v", p)
	}
	near := func(a, b float64) bool { d := a - b; return d < 1e-9 && d > -1e-9 }
	// 200k prompt (cache tokens count), 1k out: low tier.
	low := llm.Usage{InputTokens: 100_000, CacheReadTokens: 100_000, OutputTokens: 1000}
	got, _ := low.CallCost(p)
	want := 0.1*0.4 + 0.1*0.08 + 0.001*1.6
	if !near(got, want) {
		t.Fatalf("under the boundary: got %v want %v", got, want)
	}
	// 300k prompt counting cache tokens: high tier.
	high := llm.Usage{InputTokens: 100_000, CacheReadTokens: 200_000, OutputTokens: 1000}
	got, _ = high.CallCost(p)
	want = 0.1*1.2 + 0.2*0.24 + 0.001*4.8
	if !near(got, want) {
		t.Fatalf("over the boundary: got %v want %v", got, want)
	}
	// Exactly on the boundary belongs to the lower tier (range is [lo, hi]).
	edge := llm.Usage{InputTokens: 256000}
	if got, _ = edge.CallCost(p); !near(got, 0.256*0.4) {
		t.Fatalf("on the boundary: got %v", got)
	}
}

func TestFlatEntryIgnoresTiers(t *testing.T) {
	tb, err := Parse([]byte(tieredSample))
	if err != nil {
		t.Fatal(err)
	}
	p := tb.PriceFor("both/flat-and-tiers")
	if p == nil || len(p.Tiers) != 0 || p.Input != 1 || p.Output != 2 {
		t.Fatalf("flat entry changed by its tiers: %+v", p)
	}
}

func TestMalformedTiersAreIgnored(t *testing.T) {
	tier := func(rng string) string {
		return `{"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "range": ` + rng + `}`
	}
	cases := map[string]string{
		"string range":     `[` + tier(`"big"`) + `]`,
		"short range":      `[` + tier(`[0]`) + `]`,
		"gap":              `[` + tier(`[0, 10]`) + `,` + tier(`[20, 30]`) + `]`,
		"overlap":          `[` + tier(`[0, 10]`) + `,` + tier(`[5, 30]`) + `]`,
		"not from zero":    `[` + tier(`[5, 30]`) + `]`,
		"empty range":      `[` + tier(`[0, 0]`) + `]`,
		"negative":         `[{"input_cost_per_token": -1, "output_cost_per_token": 2e-06, "range": [0, 10]}]`,
		"no rates":         `[{"range": [0, 10]}]`,
		"not a list":       `{"range": [0, 10]}`,
		"empty list":       `[]`,
		"huge bound":       `[` + tier(`[0, 1e30]`) + `]`,
		"rate as string":   `[{"input_cost_per_token": "x", "range": [0, 10]}]`,
		"per-query tier":   `[{"input_cost_per_query": 0.01, "max_results_range": [0, 10]}]`,
		"second one wrong": `[` + tier(`[0, 10]`) + `,` + tier(`"x"`) + `]`,
	}
	for name, tiers := range cases {
		doc := `{"m/bad": {"tiered_pricing": ` + tiers + `}, "gpt-4o-mini": {"input_cost_per_token": 1.5e-07, "output_cost_per_token": 6e-07}}`
		tb, err := Parse([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p := tb.PriceFor("m/bad"); p != nil {
			t.Errorf("%s: malformed tiers priced the model: %+v", name, p)
		}
		if tb.PriceFor("gpt-4o-mini") == nil {
			t.Errorf("%s: the good entry was lost", name)
		}
	}
}

func TestUnsortedTiersAreOrdered(t *testing.T) {
	doc := `{"m/x": {"tiered_pricing": [
  {"input_cost_per_token": 3e-06, "output_cost_per_token": 3e-06, "range": [10, 20]},
  {"input_cost_per_token": 1e-06, "output_cost_per_token": 1e-06, "range": [0, 10]}]}}`
	tb, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	p := tb.PriceFor("m/x")
	if p == nil || p.Input != 1 || p.ForPrompt(15).Input != 3 || p.ForPrompt(5).Input != 1 {
		t.Fatalf("unsorted tiers misread: %+v", p)
	}
}
