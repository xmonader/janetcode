package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A key the program does not know is skipped and named; it never stops
// the load.
func TestUnknownKeyIsSkippedAndNamed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"modle":"x","model":"m","provider":"ollama","compact_at":7,
		"providers":{"lab":{"base_url":"http://localhost:1/v1","type":"openai","api_kye":"k"}},
		"keybindings":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(path, env(nil), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "m" || cfg.CompactAt != 7 || cfg.Providers["lab"].BaseURL == "" {
		t.Fatalf("the other keys were lost: %+v", cfg)
	}
	want := "config " + path + ": skipped unknown settings: modle, providers.lab.api_kye"
	if !slices.Contains(cfg.Notes, want) {
		t.Fatalf("notes = %q", cfg.Notes)
	}
}

// Rules on what a session may do and spend stay strict, and so does the
// managed policy.
func TestUnknownKeyStillRefusedWhereItWouldLoosen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, body := range []string{
		`{"permissions":{"denny":["bash"]}}`,
		`{"egress":{"defualt":"deny"}}`,
		`{"spend":{"dayly":1}}`,
		`{"permisions":{"deny":["bash"]}}`,
		`{"sandbx":"strict"}`,
		`{"protected_path":["x"]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{}); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Errorf("%s: %v", body, err)
		}
	}
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path, managedEnv(t, `{"settings": {"no_such_key": 1}}`, nil), Overrides{}); err == nil || !strings.Contains(err.Error(), "no_such_key") {
		t.Errorf("managed policy: %v", err)
	}
}
