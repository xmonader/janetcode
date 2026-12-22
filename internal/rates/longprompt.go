package rates

import (
	"encoding/json"
	"math"

	"github.com/xmonader/janetcode/internal/llm"
)

// LongPrompt is the rates LiteLLM writes beside an entry's flat ones for a
// call whose prompt is larger than some size: every token of such a call
// is billed at them. The sizes are the ones the table uses, spelled out as
// fields because decoding each entry a second time to find them by
// pattern tripled the time the table takes to load. The values stay raw so
// that one that is not a number costs the entry its steps and not its
// price. The batch, flex and priority rates, whose keys go on after
// "_tokens", are for calls janetcode does not make.
type LongPrompt struct {
	Input32k      json.RawMessage `json:"input_cost_per_token_above_32k_tokens"`
	Output32k     json.RawMessage `json:"output_cost_per_token_above_32k_tokens"`
	CacheRead32k  json.RawMessage `json:"cache_read_input_token_cost_above_32k_tokens"`
	CacheWrite32k json.RawMessage `json:"cache_creation_input_token_cost_above_32k_tokens"`

	Input100k      json.RawMessage `json:"input_cost_per_token_above_100k_tokens"`
	Output100k     json.RawMessage `json:"output_cost_per_token_above_100k_tokens"`
	CacheRead100k  json.RawMessage `json:"cache_read_input_token_cost_above_100k_tokens"`
	CacheWrite100k json.RawMessage `json:"cache_creation_input_token_cost_above_100k_tokens"`

	Input128k      json.RawMessage `json:"input_cost_per_token_above_128k_tokens"`
	Output128k     json.RawMessage `json:"output_cost_per_token_above_128k_tokens"`
	CacheRead128k  json.RawMessage `json:"cache_read_input_token_cost_above_128k_tokens"`
	CacheWrite128k json.RawMessage `json:"cache_creation_input_token_cost_above_128k_tokens"`

	Input200k      json.RawMessage `json:"input_cost_per_token_above_200k_tokens"`
	Output200k     json.RawMessage `json:"output_cost_per_token_above_200k_tokens"`
	CacheRead200k  json.RawMessage `json:"cache_read_input_token_cost_above_200k_tokens"`
	CacheWrite200k json.RawMessage `json:"cache_creation_input_token_cost_above_200k_tokens"`

	Input256k      json.RawMessage `json:"input_cost_per_token_above_256k_tokens"`
	Output256k     json.RawMessage `json:"output_cost_per_token_above_256k_tokens"`
	CacheRead256k  json.RawMessage `json:"cache_read_input_token_cost_above_256k_tokens"`
	CacheWrite256k json.RawMessage `json:"cache_creation_input_token_cost_above_256k_tokens"`

	Input272k      json.RawMessage `json:"input_cost_per_token_above_272k_tokens"`
	Output272k     json.RawMessage `json:"output_cost_per_token_above_272k_tokens"`
	CacheRead272k  json.RawMessage `json:"cache_read_input_token_cost_above_272k_tokens"`
	CacheWrite272k json.RawMessage `json:"cache_creation_input_token_cost_above_272k_tokens"`

	Input512k      json.RawMessage `json:"input_cost_per_token_above_512k_tokens"`
	Output512k     json.RawMessage `json:"output_cost_per_token_above_512k_tokens"`
	CacheRead512k  json.RawMessage `json:"cache_read_input_token_cost_above_512k_tokens"`
	CacheWrite512k json.RawMessage `json:"cache_creation_input_token_cost_above_512k_tokens"`
}

// tiers combines the flat rates of e with the long-prompt ones into price
// tiers, nil when there are none. A rate that a size does not restate
// keeps the value it had below it. Like parseTiers it is all or nothing:
// an unusable number leaves the flat price alone.
func (l *LongPrompt) tiers(e Entry) []llm.PriceTier {
	if l == nil {
		return nil
	}
	tier := llm.PriceTier{Input: e.Input * 1e6, Output: e.Output * 1e6, CacheRead: e.CacheRead * 1e6, CacheWrite: e.CacheWrite * 1e6}
	readNamed := e.CacheReadRaw != nil
	var out []llm.PriceTier
	for _, step := range []struct {
		above int
		rates [4]json.RawMessage
	}{
		{32_000, [4]json.RawMessage{l.Input32k, l.Output32k, l.CacheRead32k, l.CacheWrite32k}},
		{100_000, [4]json.RawMessage{l.Input100k, l.Output100k, l.CacheRead100k, l.CacheWrite100k}},
		{128_000, [4]json.RawMessage{l.Input128k, l.Output128k, l.CacheRead128k, l.CacheWrite128k}},
		{200_000, [4]json.RawMessage{l.Input200k, l.Output200k, l.CacheRead200k, l.CacheWrite200k}},
		{256_000, [4]json.RawMessage{l.Input256k, l.Output256k, l.CacheRead256k, l.CacheWrite256k}},
		{272_000, [4]json.RawMessage{l.Input272k, l.Output272k, l.CacheRead272k, l.CacheWrite272k}},
		{512_000, [4]json.RawMessage{l.Input512k, l.Output512k, l.CacheRead512k, l.CacheWrite512k}},
	} {
		next, found := tier, false
		for i, to := range []*float64{&next.Input, &next.Output, &next.CacheRead, &next.CacheWrite} {
			if len(step.rates[i]) == 0 {
				continue
			}
			var rate *float64
			if json.Unmarshal(step.rates[i], &rate) != nil || rate == nil || *rate < 0 {
				return nil
			}
			*to, found = *rate*1e6, true
		}
		if !found {
			continue
		}
		if readNamed = readNamed || len(step.rates[2]) > 0; !readNamed {
			next.CacheRead = next.Input // see cacheRead
		}
		tier.MaxPrompt = step.above
		out = append(out, tier)
		tier = next
	}
	if len(out) == 0 {
		return nil
	}
	tier.MaxPrompt = math.MaxInt32
	return append(out, tier)
}
