package main

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/managed"
)

// The managed policy holds for a subagent's model as for any other.
func TestProviderPoolHoldsTheManagedPolicy(t *testing.T) {
	cfg := &config.Config{Provider: "local", Model: "session-model", Providers: map[string]config.Provider{
		"local": {Type: config.TypeOpenAI, BaseURL: "http://localhost:1", APIKey: "k"},
	}, Managed: &managed.Policy{AllowedModels: []string{"session-*"}}}
	pool := newProviderPool(cfg, nil)
	if _, _, err := pool.For("z-ai/glm-5"); err == nil || !strings.Contains(err.Error(), "z-ai/glm-5") {
		t.Fatalf("a forbidden model got through: %v", err)
	}
	if _, _, err := pool.For("session-other"); err != nil {
		t.Fatal(err)
	}
}
