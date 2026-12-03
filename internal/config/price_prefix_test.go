package config

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// mapRates is a rate table keyed by LiteLLM name, so a test can see which
// key the lookup asked for, not just whether it got a price.
type mapRates map[string]llm.Price

func (r mapRates) PriceFor(name string) *llm.Price {
	if p, ok := r[name]; ok {
		return &p
	}
	return nil
}

func TestPriceForUsesProviderLiteLLMPrefix(t *testing.T) {
	table := mapRates{
		"zai/glm-5.3": {Input: 1.4, Output: 4.4},
		"zai/glm-5":   {Input: 1, Output: 3.2},
	}
	cases := []struct {
		name     string
		cfg      Config
		model    string
		wantKey  string // the LiteLLM key the price must come from, or "" for none
		wantNone bool
	}{
		{
			name:    "zai coding plan finds the zai key for a bare model id",
			cfg:     Config{Provider: "zai-coding-plan"},
			model:   "glm-5.3",
			wantKey: "zai/glm-5.3",
		},
		{
			name:     "a bare id with no matching key under the provider is not fuzzy matched",
			cfg:      Config{Provider: "zai-coding-plan"},
			model:    "glm-5.3-flash-x",
			wantNone: true,
		},
		{
			name:     "dashscope coding plan does not borrow zai's price for glm-5",
			cfg:      Config{Provider: "dashscope-coding"},
			model:    "glm-5",
			wantNone: true,
		},
		{
			name:     "a provider without a prefix alias does not look under zai",
			cfg:      Config{Provider: "openai"},
			model:    "glm-5.3",
			wantNone: true,
		},
		{
			name: "a model routed to another provider is priced by that provider",
			cfg: Config{
				Provider:  "zai-coding-plan",
				Providers: map[string]Provider{"zai-coding-plan": {}, "dashscope-coding": {}},
				Routes:    map[string]string{"glm-5": "dashscope-coding"},
			},
			model:    "glm-5",
			wantNone: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			cfg.RatesTable = table
			got := cfg.PriceFor(tc.model)
			if tc.wantNone {
				if got != nil {
					t.Fatalf("PriceFor(%q) = %+v, want no price", tc.model, *got)
				}
				return
			}
			want := table[tc.wantKey]
			if got == nil || got.Input != want.Input || got.Output != want.Output {
				t.Fatalf("PriceFor(%q) = %+v, want the %s rate %+v", tc.model, got, tc.wantKey, want)
			}
		})
	}
}

// An explicit "prices" entry, or a model's own listed price, still wins over
// the rate table, even when the provider prefix would match a table key.
func TestPriceForExplicitPricesBeatProviderPrefix(t *testing.T) {
	cfg := Config{
		Provider:   "zai-coding-plan",
		Prices:     map[string]llm.Price{"glm-5.3": {Input: 9}},
		RatesTable: mapRates{"zai/glm-5.3": {Input: 1.4}},
	}
	if got := cfg.PriceFor("glm-5.3"); got == nil || got.Input != 9 {
		t.Fatalf("PriceFor = %+v, want the explicit price 9", got)
	}
}
