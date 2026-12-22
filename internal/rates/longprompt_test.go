package rates

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// gemini-2.5-pro as LiteLLM writes it, with a batch rate and a one-hour
// cache rate among the keys that are not a prompt-size step, and a model
// with two steps that restates only some rates.
const longPromptSample = `{
 "gemini-2.5-pro": {
  "input_cost_per_token": 1.25e-06, "input_cost_per_token_above_200k_tokens": 2.5e-06, "input_cost_per_token_above_200k_tokens_batches": 9e-06,
  "output_cost_per_token": 1e-05, "output_cost_per_token_above_200k_tokens": 1.5e-05,
  "cache_read_input_token_cost": 1.25e-07, "cache_read_input_token_cost_above_200k_tokens": 2.5e-07,
  "cache_creation_input_token_cost_above_1hr": 9e-06, "cache_creation_input_token_cost_above_1hr_above_200k_tokens": 9e-06},
 "two-steps": {
  "input_cost_per_token": 1e-06, "input_cost_per_token_above_128k_tokens": 2e-06, "input_cost_per_token_above_32k_tokens": 1.5e-06,
  "output_cost_per_token": 4e-06, "output_cost_per_token_above_32k_tokens": 5e-06,
  "cache_read_input_token_cost": 1e-07}
}`

// LiteLLM writes a long-context surcharge as rates "above" a prompt size
// beside the flat ones. They were ignored, so a 400k prompt was priced,
// and counted against a spend cap, at half of what it cost.
func TestALongPromptIsPricedAtItsOwnRate(t *testing.T) {
	tb, err := Parse([]byte(longPromptSample))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model string
		u     llm.Usage
		want  float64
	}{
		{"gemini-2.5-pro", llm.Usage{InputTokens: 200_000, OutputTokens: 10_000}, 0.2*1.25 + 0.01*10}, // on the step: not above it
		{"gemini-2.5-pro", llm.Usage{InputTokens: 400_000, OutputTokens: 10_000}, 0.4*2.5 + 0.01*15},
		{"gemini-2.5-pro", llm.Usage{InputTokens: 50_000, CacheReadTokens: 200_000}, 0.05*2.5 + 0.2*0.25},
		{"gemini-2.5-pro", llm.Usage{InputTokens: 3_000_000}, 3 * 2.5}, // no upper end
		{"two-steps", llm.Usage{InputTokens: 10_000, OutputTokens: 1000}, 0.01*1 + 0.001*4},
		{"two-steps", llm.Usage{InputTokens: 100_000, OutputTokens: 1000}, 0.1*1.5 + 0.001*5},
		// A rate the step does not restate keeps its value.
		{"two-steps", llm.Usage{InputTokens: 100_000, CacheReadTokens: 100_000, OutputTokens: 1000}, 0.1*2 + 0.1*0.1 + 0.001*5},
	} {
		got, ok := tc.u.CallCost(tb.PriceFor(tc.model))
		if d := got - tc.want; !ok || d > 1e-9 || d < -1e-9 {
			t.Errorf("%s %+v: cost %v, want %v", tc.model, tc.u, got, tc.want)
		}
	}
	// A view that cannot see single calls prices at the flat rates.
	if p := tb.PriceFor("gemini-2.5-pro"); p.Input != 1.25 || p.Output != 10 {
		t.Errorf("flat rates changed: %+v", p)
	}
}

// Rates that cannot be used cost the entry its steps, not its price.
func TestUnusableLongPromptRatesLeaveTheFlatPrice(t *testing.T) {
	for _, bad := range []string{`-1`, `"x"`, `null`, `{}`} {
		tb, err := Parse([]byte(`{"m": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "input_cost_per_token_above_200k_tokens": ` + bad + `, "output_cost_per_token_above_200k_tokens": 5e-06}}`))
		if err != nil {
			t.Fatalf("%s: %v", bad, err)
		}
		if p := tb.PriceFor("m"); p == nil || p.Input != 1 || p.Output != 2 || len(p.Tiers) != 0 {
			t.Errorf("%s: price = %+v, want the flat one alone", bad, p)
		}
	}
}
