package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/managed"
)

const twoProviders = `{
  "provider": "keep", "model": "keep-model", "theme": "dark", "someday": {"x": 1},
  "providers": {
    "keep": {"type": "openai", "base_url": "http://keep/v1", "api_key": "fake-keep"},
    "old": {"type": "openai", "base_url": "http://old/v1", "api_key": "fake-old-1", "api_keys": ["fake-old-2"], "models": ["old-big", "both"]},
    "third": {"type": "openai", "base_url": "http://third/v1", "api_key": "fake-third", "models": ["both"]}
  },
  "routes": {"old-": "old", "kept-": "keep"},
  "favorite_models": ["old old-big", "keep keep-model"],
  "fallback_models": ["old-big", "both", "keep-model"],
  "strong_model": "old-small", "route_cheap": "keep-model", "vision_model": "old-big", "advisor_model": "both", "approver_model": "old-x"
}`

func loadFile(t *testing.T, body string, vars map[string]string) (*Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(path, env(vars), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

func TestRemoveProviderLeavesNothingPointingAtIt(t *testing.T) {
	cfg, path := loadFile(t, twoProviders, nil)
	shared := cfg.Providers
	cleared, err := cfg.RemoveProvider(path, "old", "keep-model")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, gone := range []string{"fake-old", `"old`, "old-"} {
		if strings.Contains(string(data), gone) {
			t.Errorf("file still has %q:\n%s", gone, data)
		}
	}
	for _, kept := range []string{`"theme"`, `"someday"`, "fake-keep", "fake-third", "kept-"} {
		if !strings.Contains(string(data), kept) {
			t.Errorf("file lost %q:\n%s", kept, data)
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 && filepath.Separator == '/' {
		t.Errorf("mode %v", fi.Mode())
	}
	again, err := load(path, env(nil), Overrides{})
	if err != nil {
		t.Fatalf("next start: %v", err)
	}
	for _, c := range []*Config{cfg, again} {
		if _, ok := c.Providers["old"]; ok || c.StrongModel != "" || c.VisionModel != "" || c.ApproverModel != "" {
			t.Errorf("still refers to old: %+v", c)
		}
		if c.RouteCheap != "keep-model" || c.AdvisorModel != "both" {
			t.Errorf("cleared too much: cheap %q advisor %q", c.RouteCheap, c.AdvisorModel)
		}
		if !slices.Equal(c.FallbackModels, []string{"both", "keep-model"}) || !slices.Equal(c.FavoriteModels, []string{"keep keep-model"}) {
			t.Errorf("fallbacks %v favorites %v", c.FallbackModels, c.FavoriteModels)
		}
	}
	for _, want := range []string{"strong_model", "vision_model", "approver_model", "fallback_models", "favorite_models", "routes"} {
		if !slices.Contains(cleared, want) {
			t.Errorf("cleared %v lacks %s", cleared, want)
		}
	}
	if _, ok := shared["old"]; !ok {
		t.Error("the old map, which copies share, was written to")
	}
}

// The file's default is not always the provider in use (--provider, a
// save that was not made the default): the next start must not look for
// the removed one.
func TestRemoveDefaultProviderStartsOnTheOneInUse(t *testing.T) {
	for name, body := range map[string]string{
		"named":    `{"provider": "old", "model": "old-model", "providers": {"old": {"type": "openai", "base_url": "http://old/v1", "api_key": "fake-o"}, "keep": {"type": "openai", "base_url": "http://keep/v1", "api_key": "fake-k"}}}`,
		"inferred": `{"model": "old-model", "providers": {"aaa": {"type": "openai", "base_url": "http://old/v1", "api_key": "fake-o"}, "keep": {"type": "openai", "base_url": "http://keep/v1", "api_key": "fake-k"}}}`,
		"legacy":   `{"provider": "openai", "model": "old-model", "openai": {"api_key": "fake-o"}, "providers": {"keep": {"type": "openai", "base_url": "http://keep/v1", "api_key": "fake-k"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := load(path, env(nil), Overrides{Provider: "keep", Model: "keep-model"})
			if err != nil {
				t.Fatal(err)
			}
			old := map[string]string{"named": "old", "inferred": "aaa", "legacy": "openai"}[name]
			if _, err := cfg.RemoveProvider(path, old, "keep-model"); err != nil {
				t.Fatal(err)
			}
			again, err := load(path, env(nil), Overrides{})
			if err != nil {
				t.Fatalf("next start: %v", err)
			}
			if again.Provider != "keep" || again.Model != "keep-model" {
				t.Errorf("starts on %s %s", again.Provider, again.Model)
			}
			if _, ok := again.Providers[old]; ok {
				t.Errorf("%s came back", old)
			}
		})
	}
}

func TestRemoveProviderRefusals(t *testing.T) {
	body := `{"provider": "keep", "model": "m", "providers": {"keep": {"type": "openai", "base_url": "http://k/v1", "api_key": "fake"},
	 "corp": {"type": "openai", "base_url": "http://c/v1", "api_key": "fake"}, "live": {"type": "openai", "base_url": "http://l/v1", "api_key": "fake"},
	 "mine": {"type": "openai", "base_url": "http://m/v1", "key_env": "MY_KEY"}}}`
	cfg, path := loadFile(t, body, map[string]string{"ANTHROPIC_API_KEY": "fake-env", "ZAI_API_KEY": "fake-z", "OPENCODE_GO_API_KEY": "fake-g", "MY_KEY": "fake-mine"})
	cfg.Managed = &managed.Policy{Settings: map[string]json.RawMessage{"providers": json.RawMessage(`{"corp": {}}`)}}
	before, _ := os.ReadFile(path)
	for name, want := range map[string]string{
		"keep": "in use", "anthropic": "ANTHROPIC_API_KEY", zaiCodingPlan: "ZAI_API_KEY",
		"opencode-go": "OPENCODE_GO_API_KEY", "corp": "managed policy", "nope": "not a saved provider",
	} {
		if _, err := cfg.RemoveProvider(path, name, "m"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	if err := cfg.RemoveRefusal("live", "live"); err == nil {
		t.Error("the live provider may be removed")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("a refusal wrote the file:\n%s", after)
	}
	// A key_env entry is the file's own: it goes, the variable stays.
	if _, err := cfg.RemoveProvider(path, "mine", "m"); err != nil {
		t.Errorf("key_env provider: %v", err)
	}
}
