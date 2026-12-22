package tui

import (
	"testing"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
)

// Choosing a model from a list that names no price must not drop the
// price the user configured for it from the running session either.
func TestRememberModelKeepsAConfiguredPrice(t *testing.T) {
	price := &llm.Price{Input: 3, Output: 15}
	m := &model{}
	m.opts.Config = &config.Config{Models: map[string]config.ModelMeta{"m": {ContextWindow: 1000, Price: price}}}
	m.rememberModel(llm.ModelInfo{ID: "m", ContextWindow: 2000})
	if got := m.opts.Config.Models["m"]; got.ContextWindow != 2000 || got.Price != price {
		t.Fatalf("meta = %+v, want the new window and the configured price", got)
	}
}
