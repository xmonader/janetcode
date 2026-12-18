package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionAffinityHeaderLoads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	write := func(h string) {
		body := `{"provider":"gw","model":"m","providers":{"gw":{"type":"openai","base_url":"https://gw.example/v1","api_key":"k","session_affinity_header":"` + h + `"}}}`
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(" x-session-affinity ")
	cfg, err := load(p, env(nil), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Providers["gw"].SessionAffinityHeader; got != "x-session-affinity" {
		t.Fatalf("header = %q", got)
	}
	write("bad header")
	if _, err := load(p, env(nil), Overrides{}); !errors.Is(err, ErrBadConfig) || !strings.Contains(err.Error(), "session_affinity_header") {
		t.Fatalf("invalid header name accepted: %v", err)
	}
	// Unset by default.
	if got := (Provider{}).SessionAffinityHeader; got != "" {
		t.Fatalf("default = %q", got)
	}
}
