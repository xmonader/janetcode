package llm

import "testing"

func TestParseOutputOverflow(t *testing.T) {
	for _, c := range []struct {
		name, msg string
		want      OutputOverflow
	}{
		{"anthropic", "input length and `max_tokens` exceed context limit: 188240 + 21333 > 200000, decrease input length or `max_tokens` and try again",
			OutputOverflow{200000, 188240, 21333}},
		{"openai", "This model's maximum context length is 128000 tokens. However, you requested 130000 tokens (100000 in the messages, 30000 in the completion). Please reduce the length of the messages or completion.",
			OutputOverflow{128000, 100000, 30000}},
		{"openai with functions", "This model's maximum context length is 8192 tokens. However, you requested 9000 tokens (6000 in the messages, 952 in the functions, and 2048 in the completion). Please reduce the length of the messages, functions, or completion.",
			OutputOverflow{8192, 6952, 2048}},
		{"openai completions", "This model's maximum context length is 4097 tokens, however you requested 4500 tokens (2500 in your prompt; 2000 for the completion). Please reduce your prompt; or completion length.",
			OutputOverflow{}}, // a comma, not the wording matched: compaction
		{"openai prompt", "This model's maximum context length is 4097 tokens. However, you requested 4500 tokens (2500 in your prompt; 2000 for the completion). Please reduce your prompt; or completion length.",
			OutputOverflow{4097, 2500, 2000}},
		{"vllm", "'max_tokens' or 'max_completion_tokens' is too large: 8192. This model's maximum context length is 32768 tokens and your request has 30000 input tokens (8192 > 32768 - 30000). None",
			OutputOverflow{32768, 30000, 8192}},
		{"tgi", "Input validation error: `inputs` tokens + `max_new_tokens` must be <= 4096. Given: 3000 `inputs` tokens and 2048 `max_new_tokens`",
			OutputOverflow{4096, 3000, 2048}},
		{"vllm lower bound", "This model's maximum context length is 32768 tokens. However, you requested 8192 output tokens and your prompt contains at least 24577 input tokens, for a total of at least 32769 tokens. Please reduce the length of the input prompt or the number of requested output tokens.", OutputOverflow{}},
		{"openrouter estimate", "This endpoint's maximum context length is 131072 tokens. However, you requested about 140000 tokens (100000 of text input, 5000 of tool input, 35000 in the output).", OutputOverflow{}},
		{"input alone", "prompt is too long: 210000 tokens > 200000 maximum", OutputOverflow{}},
		{"input over", "This model's maximum context length is 8192 tokens. However, you requested 11000 tokens (9000 in the messages, 2000 in the completion).", OutputOverflow{}},
		{"output cap", "max_tokens is too large: 32768. This model supports at most 16384 completion tokens", OutputOverflow{}},
	} {
		got, ok := ParseOutputOverflow(c.msg)
		if ok != (c.want != OutputOverflow{}) || got != c.want {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, ok, c.want)
		}
	}
}
