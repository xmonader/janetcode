package config

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The table files Alibaba's models under "dashscope/", with no bare
// spelling, so the metered dashscope preset has to try the prefix too,
// not only the coding plan that litellmPrefix maps.
func TestPriceForTriesAPresetsOwnNameAsLiteLLMPrefix(t *testing.T) {
	c := dashscopeConfig()
	c.RatesTable = fakeTable{"dashscope/qwen3.7-plus": &llm.Price{Input: 0.4, Output: 1.6}}
	if p := c.PriceFor("qwen3.7-plus"); p == nil || p.Input != 0.4 {
		t.Fatalf("price = %+v", p)
	}
	// A custom provider has no known prefix: its name is not a company.
	c.Providers["house"] = Provider{Type: "openai", BaseURL: "https://llm.internal/v1", Models: []string{"qwen3.7-plus"}}
	c.Routes = map[string]string{"qwen3.7-plus": "house"}
	if p := c.PriceFor("qwen3.7-plus"); p != nil {
		t.Fatalf("custom provider matched a company's rate: %+v", p)
	}
}
