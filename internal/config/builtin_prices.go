package config

import "github.com/xmonader/janetcode/internal/llm"

// builtinPrices are list prices for models the LiteLLM table lacks, read
// from the provider's own price page. They are consulted last, after the
// user's "prices" and the rate table, so neither is ever overridden; an
// entry here stops mattering once the table has the model. Keyed by the
// LiteLLM prefix of the provider that serves the model, then the model
// id, so one company's rate is never applied to another's model.
//
// dashscope/qwen3.7-flash: Alibaba Cloud Model Studio, Singapore
// (International) table, https://www.alibabacloud.com/help/en/model-studio/model-pricing
// retrieved 2026-12-03 (USD per million tokens, by prompt size: up to
// 32K 0.03 in / 0.13 out, to 256K 0.10 / 0.40, to 1M 0.20 / 0.80). The
// page says cached input "enjoys a discount" but gives no rate, so cache
// tokens are priced as ordinary input: an upper bound, not a guess at the
// discount.
//
// Not added, because the page does not list them for the international
// endpoint (the preset's): dashscope glm-5 (listed only under China
// (Beijing)) and qwen3.7-flash-coding (not on the page at all).
var builtinPrices = map[string]map[string]llm.Price{
	"dashscope": {
		"qwen3.7-flash": {
			Input: 0.03, Output: 0.13, CacheRead: 0.03, CacheWrite: 0.03,
			Tiers: []llm.PriceTier{
				{MaxPrompt: 32_000, Input: 0.03, Output: 0.13, CacheRead: 0.03, CacheWrite: 0.03},
				{MaxPrompt: 256_000, Input: 0.10, Output: 0.40, CacheRead: 0.10, CacheWrite: 0.10},
				{MaxPrompt: 1_000_000, Input: 0.20, Output: 0.80, CacheRead: 0.20, CacheWrite: 0.20},
			},
		},
	},
}

// builtinPriceFor is the built-in price of model on the provider a model
// routes to, nil when there is none. The coding plan shares its models'
// list prices with the metered endpoint (litellmPrefix).
func builtinPriceFor(provider, model string) *llm.Price {
	p, ok := builtinPrices[litellmPrefixFor(provider)][model]
	if !ok {
		return nil
	}
	p.Tiers = append([]llm.PriceTier(nil), p.Tiers...)
	return &p
}
