package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/managed"
)

// Named asks the providers what they serve when the config does not say,
// and the managed policy holds for a subagent's model as for any other.
func TestProviderPoolNamed(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Write([]byte(`{"data":[{"id":"z-ai/glm-5"},{"id":"z-ai/glm-5.3-flash"}]}`))
	}))
	defer srv.Close()
	cfg := &config.Config{Provider: "local", Model: "session-model", Providers: map[string]config.Provider{
		"local": {Type: config.TypeOpenAI, BaseURL: srv.URL, APIKey: "k"},
	}}
	pool := newProviderPool(cfg, nil)

	_, model, err := pool.Named("glm 5.3 flash")
	if err != nil || model != "z-ai/glm-5.3-flash" {
		t.Fatal(model, err)
	}
	if _, model, err = pool.Named("glm 5.4"); err == nil || !strings.Contains(err.Error(), "z-ai/glm-5") {
		t.Fatal(model, err)
	}
	if asked != 1 {
		t.Fatalf("the list was asked for %d times", asked)
	}

	cfg.Managed = &managed.Policy{AllowedModels: []string{"session-*"}}
	for name, route := range map[string]func(string) error{
		"Named": func(m string) error { _, _, err := pool.Named(m); return err },
		"For":   func(m string) error { _, _, err := pool.For(m); return err },
	} {
		if err := route("z-ai/glm-5"); err == nil || !strings.Contains(err.Error(), "z-ai/glm-5") {
			t.Errorf("%s let a forbidden model through: %v", name, err)
		}
	}
}
