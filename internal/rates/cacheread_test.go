package rates

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// An entry that names no cache-read rate says nothing about cached input,
// not that it is free: a million cached tokens used to cost $0. They are
// priced as ordinary input, the most they can cost, which is what the
// built-in prices do for a rate nobody publishes. A rate written as zero
// is a statement and stays.
func TestCachedInputWithoutARateIsPricedAsInput(t *testing.T) {
	tb, err := Parse([]byte(`{
 "flat": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06},
 "null": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "cache_read_input_token_cost": null},
 "free": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "cache_read_input_token_cost": 0},
 "discounted": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "cache_read_input_token_cost": 1e-07},
 "long": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "input_cost_per_token_above_200k_tokens": 3e-06},
 "tiered": {"tiered_pricing": [
  {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06, "range": [0, 200000]},
  {"input_cost_per_token": 3e-06, "output_cost_per_token": 4e-06, "range": [200000, 2000000]}]}
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model  string
		tokens int
		want   float64
	}{
		{"flat", 1_000_000, 1},
		{"null", 1_000_000, 1},
		{"free", 1_000_000, 0},
		{"discounted", 1_000_000, 0.1},
		{"long", 100_000, 0.1},
		{"long", 1_000_000, 3},
		{"tiered", 100_000, 0.1},
		{"tiered", 1_000_000, 3},
	} {
		got, ok := llm.Usage{CacheReadTokens: tc.tokens}.CallCost(tb.PriceFor(tc.model))
		if d := got - tc.want; !ok || d > 1e-9 || d < -1e-9 {
			t.Errorf("%s: %d cached tokens cost %v, want %v", tc.model, tc.tokens, got, tc.want)
		}
	}
}
