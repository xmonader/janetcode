package config

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/xmonader/janetcode/internal/managed"
)

func namedCfg() *Config {
	return &Config{
		Provider: "openrouter",
		Model:    "deepseek/deepseek-v4-flash",
		Listed:   &ModelLists{},
		Providers: map[string]Provider{
			"openrouter": {Type: TypeOpenAI, APIKey: "k"},
			"zhipu":      {Type: TypeOpenAI, APIKey: "k"},
		},
	}
}

var routerList = []string{
	"deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-pro", "deepseek/deepseek-v3.2",
	"z-ai/glm-5", "z-ai/glm-5.3", "z-ai/glm-5.3-flash", "z-ai/glm-5.3-flash:free", "z-ai/glm-4.6",
	"moonshotai/kimi-k2", "moonshotai/kimi-k2-0905", "moonshotai/kimi-k2-thinking",
	"anthropic/claude-sonnet-4.5", "anthropic/claude-sonnet-5", "anthropic/claude-opus-5",
	"openai/gpt-4o", "openai/gpt-4o-mini", "openai/o3", "openai/o3-mini",
}

func lists(calls *atomic.Int32) ListModelsFunc {
	return func(_ context.Context, p string) ([]string, error) {
		if calls != nil {
			calls.Add(1)
		}
		if p == "openrouter" {
			return routerList, nil
		}
		return nil, errors.New("no list")
	}
}

func TestResolveModelNameSpoken(t *testing.T) {
	for said, want := range map[string]string{
		"z-ai/glm-5.3":                "z-ai/glm-5.3",
		"glm 5.3 flash":               "z-ai/glm-5.3-flash",
		"GLM-5.3-Flash":               "z-ai/glm-5.3-flash",
		"glm5.3 flash":                "z-ai/glm-5.3-flash",
		"z ai glm 5.3 flash":          "z-ai/glm-5.3-flash",
		"glm 5.3 flash free":          "z-ai/glm-5.3-flash:free",
		"glm 5.3":                     "z-ai/glm-5.3",
		"glm 5":                       "z-ai/glm-5",
		"glm-5":                       "z-ai/glm-5",
		"deepseek flash":              "deepseek/deepseek-v4-flash",
		"deepseek 4 pro":              "deepseek/deepseek-v4-pro",
		"sonnet 4.5":                  "anthropic/claude-sonnet-4.5",
		"sonnet 4 5":                  "anthropic/claude-sonnet-4.5",
		"the opus model":              "anthropic/claude-opus-5",
		"kimi k2":                     "moonshotai/kimi-k2",
		"gpt 4o":                      "openai/gpt-4o",
		"o3":                          "openai/o3",
		"o3 mini":                     "openai/o3-mini",
		"somevendor/brand-new":        "somevendor/brand-new",
		"deepseek/deepseek-v4-flash:": "deepseek/deepseek-v4-flash:",
	} {
		_, got, err := namedCfg().ResolveModelName(context.Background(), said, lists(nil))
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", said, got, err, want)
		}
	}
}

func TestResolveModelNameRefuses(t *testing.T) {
	for said, has := range map[string]string{
		"kimi k3":        "moonshotai/kimi-k2", // another version
		"glm 5.4":        "no model matches",
		"glm 5.3 pro":    "z-ai/glm-5.3",
		"gpt 4":          "openai/gpt-4o", // the o is not optional
		"deepseek":       "matches several models: deepseek/",
		"sonnet":         "matches several models: anthropic/claude-sonnet-4.5, anthropic/claude-sonnet-5",
		"flash":          "matches several models",
		"deepseek-chat":  "no model matches",
		"gemini":         "ask the user",
		"kimi k2 250905": "no model matches",
	} {
		_, got, err := namedCfg().ResolveModelName(context.Background(), said, lists(nil))
		if err == nil || !strings.Contains(err.Error(), has) {
			t.Errorf("%q = %q, %v; want an error with %q", said, got, err, has)
		}
	}
}

func TestResolveModelNameLocalFirst(t *testing.T) {
	c := namedCfg()
	var calls atomic.Int32
	for _, said := range []string{"deepseek/deepseek-v4-flash", "deepseek v4 flash", "deepseek flash"} {
		p, m, err := c.ResolveModelName(context.Background(), said, lists(&calls))
		if err != nil || p != "openrouter" || m != "deepseek/deepseek-v4-flash" || calls.Load() != 0 {
			t.Errorf("%q = %s %s %v after %d lists", said, p, m, err, calls.Load())
		}
	}
	c.ResolveModelName(context.Background(), "glm 5.3", lists(&calls))
	c.ResolveModelName(context.Background(), "glm 5.3 flash", lists(&calls))
	if calls.Load() != 2 {
		t.Errorf("each provider is asked once, got %d calls", calls.Load())
	}
}

func TestResolveModelNameProviderChoice(t *testing.T) {
	c := namedCfg()
	c.Providers["zhipu"] = Provider{Type: TypeOpenAI, APIKey: "k", Models: []string{"glm-9", "shared-1"}}
	c.Providers["openrouter"] = Provider{Type: TypeOpenAI, APIKey: "k", Models: []string{"z-ai/glm-9", "shared-1"}}
	for said, want := range map[string]string{
		"glm-9":    "zhipu glm-9",
		"glm 9":    "openrouter z-ai/glm-9", // one model, the session's provider
		"shared-1": "openrouter shared-1",
	} {
		p, m, err := c.ResolveModelName(context.Background(), said, nil)
		if err != nil || p+" "+m != want {
			t.Errorf("%q = %s %s %v; want %s", said, p, m, err, want)
		}
	}
	c.Routes = map[string]string{"shared-1": "zhipu"}
	if p, _, _ := c.ResolveModelName(context.Background(), "shared-1", nil); p != "zhipu" {
		t.Errorf("a route wins, got %s", p)
	}
}

func TestResolveModelNameAliases(t *testing.T) {
	c := namedCfg()
	c.ModelAliases = map[string]string{
		"fast":          "glm 5.3 flash",
		"z-ai/glm-5":    "z-ai/glm-4.6", // an exact id wins
		"kimi k2":       "z-ai/glm-4.6", // an alias wins over words
		"own":           "my-local-model",
		"broken":        "glm 99",
		"loopy":         "loopy",
		"the big one":   "openai/o3",
		"deepseek-pro4": "deepseek/deepseek-v4-pro",
	}
	c.StrongModel = "anthropic/claude-opus-5"
	for said, want := range map[string]string{
		"fast":       "z-ai/glm-5.3-flash",
		"Fast":       "z-ai/glm-5.3-flash",
		"z-ai/glm-5": "z-ai/glm-5",
		"kimi k2":    "z-ai/glm-4.6",
		"own":        "my-local-model",
		"loopy":      "loopy",
		"big one":    "",
		"strong":     "anthropic/claude-opus-5",
	} {
		_, got, err := c.ResolveModelName(context.Background(), said, lists(nil))
		if got != want || (want == "") != (err != nil) {
			t.Errorf("%q = %q, %v; want %q", said, got, err, want)
		}
	}
	if _, _, err := c.ResolveModelName(context.Background(), "broken", lists(nil)); err == nil || !strings.Contains(err.Error(), `alias "broken"`) {
		t.Errorf("broken alias: %v", err)
	}
}

func TestResolveModelNamePolicy(t *testing.T) {
	c := namedCfg()
	c.Managed = &managed.Policy{AllowedModels: []string{"deepseek/*"}}
	if _, m, err := c.ResolveModelName(context.Background(), "glm 5.3", lists(nil)); err == nil || !strings.Contains(err.Error(), "z-ai/glm-5.3") {
		t.Errorf("the resolved id is checked: %q %v", m, err)
	}
	if _, _, err := c.ResolveModelName(context.Background(), "deepseek pro", lists(nil)); err != nil {
		t.Error(err)
	}
}

func TestResolveModelNameUnreadableList(t *testing.T) {
	c := namedCfg()
	_, _, err := c.ResolveModelName(context.Background(), "nothing 7", func(context.Context, string) ([]string, error) {
		return nil, errors.New("secret detail")
	})
	if err == nil || !strings.Contains(err.Error(), "could not be read: openrouter, zhipu") || strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
}

func TestApplyModelAlias(t *testing.T) {
	old := map[string]string{"a": "x"}
	c := &Config{ModelAliases: old}
	if _, err := ApplyKV(c, "model_aliases.fast", "z-ai/glm-5.3-flash"); err != nil {
		t.Fatal(err)
	}
	if len(old) != 1 || !slices.Equal(c.AliasNames(), []string{"a", "fast"}) {
		t.Fatalf("%v %v", old, c.ModelAliases)
	}
	if _, err := ApplyKV(c, "model_aliases.a", ""); err != nil || !slices.Equal(c.AliasNames(), []string{"fast"}) {
		t.Fatal(err, c.ModelAliases)
	}
	if _, err := ApplyKV(c, "model_aliases.a/b", "x"); err == nil {
		t.Fatal("a / in an alias name")
	}
	c.Managed = &managed.Policy{Settings: map[string]json.RawMessage{"model_aliases": []byte("{}")}}
	if _, err := ApplyKV(c, "model_aliases.fast", "y"); err == nil {
		t.Fatal("a managed key is locked")
	}
}
