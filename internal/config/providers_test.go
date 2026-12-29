package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/perm"
)

func TestProviderLabelNamesWhereOpenAIPoints(t *testing.T) {
	for url, want := range map[string]string{
		"":                             "openai",
		"https://api.openai.com/v1":    "openai",
		"https://openrouter.ai/api/v1": "openrouter",
		"https://api.deepseek.com/v1":  "deepseek",
		"http://localhost:11434/v1":    "ollama",
		"http://gpu-box:8000/v1":       "gpu-box:8000",
	} {
		if got := (Provider{Type: "openai", BaseURL: url}).Label("openai"); got != want {
			t.Errorf("Label(%q) = %q, want %q", url, got, want)
		}
	}
	if got := (Provider{BaseURL: "https://openrouter.ai/api/v1"}).Label("mine"); got != "mine" {
		t.Errorf("a named provider was relabelled: %q", got)
	}
}

func TestUseEnvKeyAndUpdateProviderKeepDefault(t *testing.T) {
	env := func(k string) string {
		if k == "MY_KEY" {
			return "a, b"
		}
		return ""
	}
	var p Provider
	if err := p.UseEnvKey("NOPE", env); err == nil {
		t.Fatal("unset variable accepted")
	}
	if err := p.UseEnvKey("MY_KEY", env); err != nil || p.KeyEnv != "MY_KEY" || len(p.Keys()) != 2 || !p.KeysFromEnv() {
		t.Fatalf("p = %+v, %v", p, err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Update(path, "first", Provider{Type: "openai", BaseURL: "http://x/v1"}, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := UpdateProvider(path, "mine", p, "m2"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var saved struct {
		Provider  string
		Model     string
		Providers map[string]Provider
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Provider != "first" || saved.Model != "m1" || saved.Providers["mine"].KeyEnv != "MY_KEY" || len(saved.Providers["mine"].Keys()) != 0 {
		t.Fatalf("file = %s", data)
	}
}

// A config.json kept in a dotfiles repository is a symlink. Every save
// used to replace the link with a file of its own, so the copy under
// version control silently stopped being the one in use.
func TestSavesWriteThroughASymlinkedConfig(t *testing.T) {
	rule, err := perm.Parse("bash(make test)")
	if err != nil {
		t.Fatal(err)
	}
	for name, save := range map[string]func(string) error{
		"UpdateKey":     func(p string) error { return UpdateKey(p, "theme", "light") },
		"Update":        func(p string) error { return Update(p, "mine", Provider{Type: "openai"}, "m") },
		"AddPermission": func(p string) error { return AddPermission(p, "allow", rule) },
		"SaveModelMeta": func(p string) error { return SaveModelMeta(p, "m", ModelMeta{ContextWindow: 1000}) },
	} {
		dir := t.TempDir()
		target, link := filepath.Join(dir, "dotfiles.json"), filepath.Join(dir, "config.json")
		if err := os.WriteFile(target, []byte(`{"compact_at": 5}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skip(err)
		}
		if err := save(link); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s replaced the link with a file", name)
		}
		data, _ := os.ReadFile(target)
		if !strings.Contains(string(data), "compact_at") || string(data) == `{"compact_at": 5}` {
			t.Errorf("%s: the linked file holds %s", name, data)
		}
		if st, _ := os.Stat(target); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode = %v; a config holds keys and is kept private", name, st.Mode().Perm())
		}
	}
}
