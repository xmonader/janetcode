package config

import (
	"math"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

type fakeTable map[string]*llm.Price

func (f fakeTable) PriceFor(m string) *llm.Price { return f[m] }

func dashscopeConfig() *Config {
	return &Config{
		Provider: "dashscope",
		Providers: map[string]Provider{
			"dashscope": {Type: "openai", BaseURL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"},
		},
	}
}

func TestBuiltinPriceFillsAModelTheTableLacks(t *testing.T) {
	c := dashscopeConfig()
	c.RatesTable = fakeTable{}
	p := c.PriceFor("qwen3.7-flash")
	if p == nil || len(p.Tiers) != 3 {
		t.Fatalf("price = %+v", p)
	}
	if got := p.ForPrompt(300_000); math.Abs(got.Input-0.20) > 1e-12 || math.Abs(got.Output-0.80) > 1e-12 {
		t.Fatalf("300k tier = %+v", got)
	}
	if got := p.ForPrompt(20_000); math.Abs(got.Input-0.03) > 1e-12 {
		t.Fatalf("20k tier = %+v", got)
	}
	// With no rate table at all the built-in still answers.
	c.RatesTable = nil
	if c.PriceFor("qwen3.7-flash") == nil {
		t.Fatal("no table: built-in price lost")
	}
}

// The user's price and the rate table both beat the built-in, and a
// caller cannot corrupt the shared entry.
func TestBuiltinPriceNeverOverridesConfigOrTable(t *testing.T) {
	c := dashscopeConfig()
	c.RatesTable = fakeTable{"dashscope/qwen3.7-flash": &llm.Price{Input: 9, Output: 9}}
	c.Provider = "dashscope-coding"
	c.Providers["dashscope-coding"] = Provider{Type: "openai", BaseURL: "https://coding-intl.dashscope.aliyuncs.com/v1"}
	if p := c.PriceFor("qwen3.7-flash"); p == nil || p.Input != 9 {
		t.Fatalf("table lost to built-in: %+v", p)
	}
	c.Prices = map[string]llm.Price{"qwen3.7-flash": {Input: 7, Output: 7}}
	if p := c.PriceFor("qwen3.7-flash"); p.Input != 7 {
		t.Fatalf("config lost: %+v", p)
	}
	c2 := dashscopeConfig()
	p := c2.PriceFor("qwen3.7-flash")
	p.Tiers[0].Input = 99
	if again := c2.PriceFor("qwen3.7-flash"); again.Tiers[0].Input != 0.03 {
		t.Fatalf("shared entry was mutated: %+v", again.Tiers[0])
	}
}

// Another provider's model of the same name, and the ids the price page
// does not list for this endpoint, stay unpriced.
func TestBuiltinPriceDoesNotGuess(t *testing.T) {
	c := dashscopeConfig()
	for _, m := range []string{"glm-5", "qwen3.7-flash-coding", "unknown-model"} {
		if p := c.PriceFor(m); p != nil {
			t.Errorf("%s priced: %+v", m, p)
		}
	}
	other := &Config{Provider: "openrouter", Providers: map[string]Provider{"openrouter": {Type: "openai", BaseURL: "https://openrouter.ai/api/v1"}}}
	if p := other.PriceFor("qwen3.7-flash"); p != nil {
		t.Errorf("another provider got dashscope's rate: %+v", p)
	}
}
