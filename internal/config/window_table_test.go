package config

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

type windowRates map[string]int

func (windowRates) PriceFor(string) *llm.Price  { return nil }
func (w windowRates) WindowFor(name string) int { return w[name] }

func TestMetaForWindowPrecedence(t *testing.T) {
	c := &Config{
		Provider:   "zai-coding-plan",
		Model:      "glm-x",
		Models:     map[string]ModelMeta{"set/model": {ContextWindow: 1000}},
		RatesTable: windowRates{"set/model": 2000, "claude-x": 3000, "zai/glm-x": 4000, "glm-x": 5000, "other": 6000},
	}
	for model, want := range map[string]int{
		"set/model": 1000,    // the config wins
		"claude-x":  200_000, // then the known families
		"glm-x":     4000,    // then the table, under the provider's name
		"other":     6000,
		"nowhere":   0,
	} {
		if got := c.MetaFor(model).ContextWindow; got != want {
			t.Errorf("MetaFor(%q) window = %d, want %d", model, got, want)
		}
	}
}
