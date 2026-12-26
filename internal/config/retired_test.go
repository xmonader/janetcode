package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A setting janetcode no longer has is ignored wherever it is met, so an
// old configuration keeps loading; a key that never existed is still an
// error.
func TestRetiredKeyIsIgnoredEverywhere(t *testing.T) {
	retiredKeys["test_gone"] = nowAlwaysOn
	t.Cleanup(func() { delete(retiredKeys, "test_gone") })

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"provider":"ollama","model":"m","Test_Gone":false,"compact_at":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := managedEnv(t, `{"settings": {"test_gone": false, "effort": "high"}}`, nil)
	cfg, err := load(path, env, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CompactAt != 7 || cfg.Effort != "high" {
		t.Fatalf("the other keys were lost: compact_at=%d effort=%q", cfg.CompactAt, cfg.Effort)
	}
	if cfg.Managed.Locked("test_gone") || !cfg.Managed.Locked("effort") {
		t.Fatalf("locked keys = %v", cfg.Managed.LockedKeys())
	}
	v, err := ApplyKV(cfg, "test_gone", "false")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := v.(Gone); !ok || got != "test_gone is no longer a setting: it is always on." {
		t.Fatalf("/config answered %v", v)
	}

	if err := os.WriteFile(path, []byte(`{"test_gone":true,"no_such_key":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path, env, Overrides{}); err == nil || !strings.Contains(err.Error(), "no_such_key") {
		t.Fatalf("an unknown key was accepted: %v", err)
	}
}
