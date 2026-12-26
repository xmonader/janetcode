package config

import (
	"encoding/json"
	"errors"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"

	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaultsFromEnvOnly(t *testing.T) {
	cfg, err := load(filepath.Join(t.TempDir(), "missing.json"), env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "anthropic" || cfg.Model != DefaultModel || cfg.MaxTokens != DefaultMaxTokens || cfg.Providers["anthropic"].APIKey != "sk" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if !cfg.ThinkingEnabled() {
		t.Fatal("thinking should default on")
	}
}

// ANTHROPIC_AUTH_TOKEN is read as Claude Code reads it: the key sent as a
// bearer token, for a gateway in front of the Messages API that refuses
// x-api-key. An ANTHROPIC_API_KEY beside it wins.
func TestAnthropicAuthTokenFromEnv(t *testing.T) {
	dir := t.TempDir()
	cfg, err := load(filepath.Join(dir, "missing.json"), env(map[string]string{"ANTHROPIC_AUTH_TOKEN": "tok", "ANTHROPIC_BASE_URL": "https://gw.example"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["anthropic"]
	if cfg.Provider != "anthropic" || p.APIKey != "tok" || !p.Bearer() || p.BaseURL != "https://gw.example" || !p.KeysFromEnv() {
		t.Fatalf("provider = %+v", p)
	}
	cfg, err = load(filepath.Join(dir, "missing.json"), env(map[string]string{"ANTHROPIC_AUTH_TOKEN": "tok", "ANTHROPIC_API_KEY": "key"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Providers["anthropic"]; p.APIKey != "key" || p.Bearer() {
		t.Fatalf("x-api-key variable lost to the token: %+v", p)
	}
	path := filepath.Join(dir, "config.json")
	os.WriteFile(path, []byte(`{"providers":{"gw":{"type":"anthropic","api_key":"k","auth":"basic"}}}`), 0o600)
	if _, err := load(path, env(nil), Overrides{}); err == nil || !strings.Contains(err.Error(), "auth") {
		t.Fatalf("unknown auth accepted: %v", err)
	}
}

func TestProviderInferredFromKey(t *testing.T) {
	cfg, err := load(filepath.Join(t.TempDir(), "missing.json"), env(map[string]string{"OPENAI_API_KEY": "k", "JANETCODE_MODEL": "m"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openai" || cfg.Model != "m" {
		t.Fatalf("cfg = %+v", cfg)
	}
	// Both keys present: Anthropic stays the default.
	cfg, err = load(filepath.Join(t.TempDir(), "missing.json"), env(map[string]string{"OPENAI_API_KEY": "k", "ANTHROPIC_API_KEY": "a"}), Overrides{})
	if err != nil || cfg.Provider != "anthropic" {
		t.Fatalf("cfg = %+v, err = %v", cfg, err)
	}
	// An explicit provider is never overridden by inference.
	if _, err := load(filepath.Join(t.TempDir(), "missing.json"), env(map[string]string{"OPENAI_API_KEY": "k", "JANETCODE_PROVIDER": "anthropic"}), Overrides{}); err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingKeyErrors(t *testing.T) {
	if _, err := load(filepath.Join(t.TempDir(), "x.json"), env(nil), Overrides{}); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("err = %v", err)
	}
	if _, err := load(filepath.Join(t.TempDir(), "x.json"), env(map[string]string{"OPENAI_API_KEY": "k"}), Overrides{Provider: "openai"}); err == nil || !strings.Contains(err.Error(), "needs a model") {
		t.Fatalf("err = %v", err)
	}
	if _, err := load(filepath.Join(t.TempDir(), "x.json"), env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{Provider: "nosuch"}); err == nil || !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("err = %v", err)
	}
	if _, err := load(filepath.Join(t.TempDir(), "x.json"), env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{Effort: "ultra"}); err == nil || !strings.Contains(err.Error(), "invalid effort") {
		t.Fatalf("err = %v", err)
	}
}

func TestThemeValidation(t *testing.T) {
	key := env(map[string]string{"ANTHROPIC_API_KEY": "k"})
	// A builtin name is accepted and the resolved set is populated.
	cfg, err := load(filepath.Join(t.TempDir(), "x.json"), env(map[string]string{"ANTHROPIC_API_KEY": "k", "JANETCODE_THEME": "gruvbox"}), Overrides{})
	if err != nil {
		t.Fatalf("builtin theme rejected: %v", err)
	}
	if cfg.Theme != "gruvbox" || cfg.ThemeSet == nil || !cfg.ThemeSet.Has("gruvbox") {
		t.Fatalf("theme set not built: theme=%q set=%v", cfg.Theme, cfg.ThemeSet)
	}
	// An unknown name is a bad-config error naming the fix.
	if _, err := load(filepath.Join(t.TempDir(), "x.json"), env(map[string]string{"ANTHROPIC_API_KEY": "k", "JANETCODE_THEME": "nope"}), Overrides{}); err == nil || !errors.Is(err, ErrBadConfig) || !strings.Contains(err.Error(), "unknown theme") {
		t.Fatalf("unknown theme err = %v", err)
	}
	// A user theme with a bad colour is ErrBadConfig, naming the theme and field.
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"theme":"mine","themes":{"mine":{"base":"default","roles":{"accent":"nope"}}}}`), 0o600)
	if _, err := load(p, key, Overrides{}); err == nil || !errors.Is(err, ErrBadConfig) || !strings.Contains(err.Error(), "mine") || !strings.Contains(err.Error(), "accent") {
		t.Fatalf("bad user-theme colour err = %v", err)
	}
	// A user theme that inherits from a base and overrides one role loads
	// and is selectable.
	os.WriteFile(p, []byte(`{"theme":"mine","themes":{"mine":{"base":"nord","dark":true,"roles":{"accent":"#010203"}}}}`), 0o600)
	cfg, err = load(p, key, Overrides{})
	if err != nil {
		t.Fatalf("valid user theme rejected: %v", err)
	}
	if th, ok := cfg.ThemeSet.Get("mine"); !ok || th.Get("accent").Dark != "#010203" {
		t.Fatalf("user theme not resolved: %+v", th)
	}
	// --theme overrides the file and is validated too.
	os.WriteFile(p, []byte(`{"theme":"gruvbox"}`), 0o600)
	if _, err := load(p, key, Overrides{Theme: "ghost"}); err == nil || !strings.Contains(err.Error(), "unknown theme") {
		t.Fatalf("--theme override not validated: %v", err)
	}
}

func TestFileEnvOverridePrecedence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"provider":"openai","model":"file-model","max_tokens":123,"thinking":false,
	  "openai":{"api_key":"filekey","base_url":"http://file"},"auto_approve":false,"max_iterations":7}`), 0o600)
	cfg, err := load(p, env(map[string]string{"OPENAI_BASE_URL": "http://env", "JANETCODE_MODEL": "env-model"}), Overrides{Model: "flag-model", AutoApprove: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openai" || cfg.Model != "flag-model" || cfg.Providers["openai"].BaseURL != "http://env" || cfg.Providers["openai"].APIKey != "filekey" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if !cfg.AutoApprove || cfg.MaxTokens != 123 || cfg.MaxIterations != 7 || !cfg.ThinkingEnabled() {
		t.Fatalf("cfg = %+v", cfg)
	}
	os.WriteFile(p, []byte(`{"bogus":1}`), 0o600)
	if _, err := load(p, env(nil), Overrides{}); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected unknown-field error, got %v", err)
	}
}

func TestThinkingHeuristic(t *testing.T) {
	c := &Config{Model: "claude-haiku-4-5"}
	if c.ThinkingEnabled() {
		t.Fatal("haiku should default thinking off")
	}
	c.Model = "claude-opus-5"
	if !c.ThinkingEnabled() {
		t.Fatal("thinking should be on for a model that takes it")
	}
}

func TestWriteExampleParses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := WriteExample()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteExample(); err == nil {
		t.Fatal("second write should refuse to overwrite")
	}
	cfg, err := load(p, env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{})
	if err != nil || cfg.CompactAt != 80000 || cfg.Theme != "auto" || cfg.Effort != "high" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestPriceFor(t *testing.T) {
	c := &Config{Prices: map[string]llm.Price{"claude": {Input: 1}, "claude-opus": {Input: 2}, "exact-model": {Input: 3}}}
	if p := c.PriceFor("exact-model"); p == nil || p.Input != 3 {
		t.Fatalf("exact = %+v", p)
	}
	if p := c.PriceFor("claude-opus-5"); p == nil || p.Input != 2 {
		t.Fatalf("longest prefix = %+v", p)
	}
	if p := c.PriceFor("claude-haiku"); p == nil || p.Input != 1 {
		t.Fatalf("short prefix = %+v", p)
	}
	if p := c.PriceFor("gpt"); p != nil {
		t.Fatalf("unknown = %+v", p)
	}
}

// A broker model no table knows is priced by the config, with the cached
// rate under either name, and the config beats a built-in table.
func TestPricesConfigOverridesAndCachedInputAlias(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"prices":{"geomind-coding":{"input":0.3,"output":1.2,"cached_input":0.03},"gpt":{"input":9,"cache_read":0.9}}}`), &c); err != nil {
		t.Fatal(err)
	}
	if p := c.PriceFor("geomind-coding"); p == nil || p.Input != 0.3 || p.Output != 1.2 || p.CacheRead != 0.03 {
		t.Fatalf("geomind-coding = %+v", p)
	}
	if p := c.PriceFor("gpt-5"); p == nil || p.Input != 9 || p.CacheRead != 0.9 {
		t.Fatalf("cache_read = %+v", p)
	}
	u := llm.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	if usd, ok := u.Cost(c.PriceFor("geomind-coding")); !ok || usd < 1.499 || usd > 1.501 {
		t.Fatalf("cost = %v %v", usd, ok)
	}
}

func TestProvidersMapMultipleKeysAndPresets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"providers":{
	  "openrouter":{"api_key":"k1","api_keys":["k2","k1"],"model":"deepseek/deepseek-v4-flash"},
	  "ollama":{}}}`), 0o600)
	cfg, err := load(p, env(nil), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	// Inferred: no anthropic key, first configured provider with keys.
	if cfg.Provider != "openrouter" || cfg.Model != "deepseek/deepseek-v4-flash" {
		t.Fatalf("provider/model = %s/%s", cfg.Provider, cfg.Model)
	}
	a := cfg.Active()
	if a.Type != "openai" || a.BaseURL != "https://openrouter.ai/api/v1" || strings.Join(a.Keys(), ",") != "k1,k2" {
		t.Fatalf("active = %+v", a)
	}
	// A keyless local preset is fine; a keyless hosted one is not.
	cfg, err = load(p, env(nil), Overrides{Provider: "ollama", Model: "llama3"})
	if err != nil || cfg.Active().BaseURL != "http://localhost:11434/v1" || cfg.Active().NeedsKey() {
		t.Fatalf("ollama: %+v %v", cfg, err)
	}
	if _, err := load(p, env(nil), Overrides{Provider: "groq", Model: "x"}); err == nil || !strings.Contains(err.Error(), `providers.groq.api_key`) {
		t.Fatalf("groq without key: %v", err)
	}
	// Env keys can be a comma-separated list and replace the file's.
	cfg, err = load(p, env(map[string]string{"OPENAI_API_KEY": "e1, e2", "JANETCODE_PROVIDER": "openai", "JANETCODE_MODEL": "gpt"}), Overrides{})
	if err != nil || strings.Join(cfg.Active().Keys(), ",") != "e1,e2" || cfg.Active().BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("env keys: %+v %v", cfg.Active(), err)
	}
}

func TestProviderOverrideUsesItsOwnModel(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"provider":"anthropic","model":"claude-opus-5","providers":{
	  "anthropic":{"api_key":"a"},
	  "deepseek":{"api_key":"d","model":"deepseek-chat"}}}`), 0o600)
	cfg, err := load(p, env(nil), Overrides{Provider: "deepseek"})
	if err != nil || cfg.Model != "deepseek-chat" {
		t.Fatalf("model = %q, %v", cfg.Model, err)
	}
	cfg, err = load(p, env(nil), Overrides{Provider: "deepseek", Model: "deepseek-reasoner"})
	if err != nil || cfg.Model != "deepseek-reasoner" {
		t.Fatalf("model = %q, %v", cfg.Model, err)
	}
	cfg, err = load(p, env(nil), Overrides{})
	if err != nil || cfg.Model != "claude-opus-5" || cfg.Provider != "anthropic" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
}

func TestUpdateEditsOnlyProviderKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	// Missing file and directory are created.
	pr := Provider{Type: "openai", BaseURL: "https://openrouter.ai/api/v1"}
	pr.SetKeys([]string{"k1", "k2"})
	if err := Update(p, "openrouter", pr, "m1"); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}
	cfg, err := load(p, env(nil), Overrides{})
	if err != nil || cfg.Provider != "openrouter" || cfg.Model != "m1" || strings.Join(cfg.Active().Keys(), ",") != "k1,k2" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	// Other settings and other providers survive; env keys are not written.
	os.WriteFile(p, []byte(`{"max_tokens": 5, "theme": "dark", "providers": {"openrouter": {"type":"openai","api_key":"file-k"}, "x": {"type":"openai","api_key":"xx","base_url":"http://x"}}}`), 0o600)
	cfg, err = load(p, env(map[string]string{"OPENAI_API_KEY": "secret"}), Overrides{Provider: "openai", Model: "gpt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Update(p, "openai", cfg.Active(), "gpt-2"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("env key persisted: %s", raw)
	}
	cfg, err = load(p, env(nil), Overrides{Provider: "x"})
	if err != nil || cfg.MaxTokens != 5 || cfg.Theme != "dark" || cfg.Active().APIKey != "xx" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	// The file's provider has no key while two others do: the load says
	// so and uses one of them rather than failing.
	if cfg, err := load(p, env(nil), Overrides{}); err != nil || cfg.Provider == "openai" || len(cfg.Active().Keys()) == 0 || len(cfg.Notes) != 1 || !strings.Contains(cfg.Notes[0], `"openai" has no API key`) {
		t.Fatalf("keyless file provider: %+v %v", cfg, err)
	}
	if _, err := load(p, env(nil), Overrides{Provider: "openai"}); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("an insisted-on openai entry without key should fail: %v", err)
	}
	// Existing file keys are kept when the in-memory keys came from env.
	cfg, err = load(p, env(map[string]string{"OPENAI_API_KEY": "secret"}), Overrides{Provider: "openrouter", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	e := cfg.Providers["openrouter"]
	if e.APIKey != "file-k" {
		t.Fatalf("openrouter entry = %+v", e)
	}
	an := cfg.Providers["openai"]
	if err := Update(p, "openai", an, "gpt"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(p)
	if strings.Contains(string(raw), "secret") || !strings.Contains(string(raw), "file-k") {
		t.Fatalf("file = %s", raw)
	}
}

func TestAddPermissionKeepsOtherKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte("{\n  \"model\": \"m\",\n  \"providers\": {\"x\": {\"type\": \"openai\", \"api_key\": \"k\"}}\n}\n"), 0o600)
	r, _ := perm.Parse("bash(go test *)")
	if err := AddPermission(p, "allow", r); err != nil {
		t.Fatal(err)
	}
	if err := AddPermission(p, "allow", r); err != nil { // idempotent
		t.Fatal(err)
	}
	d, _ := perm.Parse("bash(git push*)")
	if err := AddPermission(p, "deny", d); err != nil {
		t.Fatal(err)
	}
	if err := AddPermission(p, "maybe", d); err == nil {
		t.Fatal("bad kind accepted")
	}
	data, _ := os.ReadFile(p)
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	perms := raw["permissions"].(map[string]any)
	if raw["model"] != "m" || len(perms["allow"].([]any)) != 1 || perms["allow"].([]any)[0] != "bash(go test *)" || perms["deny"].([]any)[0] != "bash(git push*)" {
		t.Fatalf("config = %s", data)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	// A fresh file works too.
	if err := AddPermission(filepath.Join(t.TempDir(), "new.json"), "allow", r); err != nil {
		t.Fatal(err)
	}
}

func TestModelMetaSaveAndLookup(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte("{\n  \"model\": \"m\"\n}\n"), 0o600)
	meta := ModelMeta{ContextWindow: 131072, MaxOutput: 8192, Price: &llm.Price{Input: 0.15, Output: 0.6}}
	if err := SaveModelMeta(p, "deepseek/deepseek-v4-flash", meta); err != nil {
		t.Fatal(err)
	}
	if err := SaveModelMeta(p, "deepseek/deepseek-v4-flash", meta); err != nil { // unchanged: no-op
		t.Fatal(err)
	}
	if err := SaveModelMeta(p, "empty", ModelMeta{}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	models := raw["models"].(map[string]any)
	if raw["model"] != "m" || len(models) != 1 || models["deepseek/deepseek-v4-flash"].(map[string]any)["context_window"].(float64) != 131072 {
		t.Fatalf("config = %s", data)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if m := cfg.MetaFor("deepseek/deepseek-v4-flash"); m.ContextWindow != 131072 || m.Price == nil || m.Price.Output != 0.6 {
		t.Fatalf("meta = %+v", m)
	}
	if got := cfg.PriceFor("deepseek/deepseek-v4-flash"); got == nil || got.Input != 0.15 {
		t.Fatalf("PriceFor via models = %+v", got)
	}
	cfg.Prices = map[string]llm.Price{"deepseek/": {Input: 9}}
	if got := cfg.PriceFor("deepseek/deepseek-v4-flash"); got == nil || got.Input != 9 {
		t.Fatal("explicit prices must win over listed ones")
	}
	if m := cfg.MetaFor("claude-opus-5"); m.ContextWindow != 200_000 {
		t.Fatalf("known window = %+v", m)
	}
	if m := cfg.MetaFor("mystery"); m.ContextWindow != 0 || m.Price != nil {
		t.Fatalf("unknown = %+v", m)
	}
}

// TestKeylessFileProviderYieldsToOneWithAKey: the --init template names
// anthropic with an empty key. A user who then exports an OpenAI-
// compatible key and model gets that provider, not "no API key". An
// explicit choice, on the command line or in the environment, is kept
// as given, and a local server is not abandoned for having no key.
func TestKeylessFileProviderYieldsToOneWithAKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"provider":"anthropic","model":"claude-opus-5","providers":{"anthropic":{"type":"anthropic","api_key":""},"openrouter":{"type":"openai","base_url":"https://openrouter.ai/api/v1","api_key":""}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(path, env(map[string]string{"OPENAI_API_KEY": "k", "OPENAI_BASE_URL": "https://openrouter.ai/api/v1", "JANETCODE_MODEL": "qwen/qwen3.7-flash"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers[cfg.Provider].Type != "openai" || cfg.Model != "qwen/qwen3.7-flash" || len(cfg.Providers[cfg.Provider].Keys()) == 0 || len(cfg.Notes) != 1 {
		t.Fatalf("provider = %q model = %q notes = %v", cfg.Provider, cfg.Model, cfg.Notes)
	}
	if _, err := load(path, env(map[string]string{"OPENAI_API_KEY": "k", "JANETCODE_MODEL": "m"}), Overrides{Provider: "anthropic"}); err == nil {
		t.Fatal("an explicit provider without a key must still fail")
	}
	if _, err := load(path, env(map[string]string{"OPENAI_API_KEY": "k", "JANETCODE_MODEL": "m", "JANETCODE_PROVIDER": "anthropic"}), Overrides{}); err == nil {
		t.Fatal("a provider named in the environment must be kept")
	}
	local := filepath.Join(dir, "local.json")
	if err := os.WriteFile(local, []byte(`{"provider":"ollama","model":"qwen3-coder","providers":{"ollama":{"type":"openai","base_url":"http://localhost:11434/v1"},"openrouter":{"type":"openai","base_url":"https://openrouter.ai/api/v1","api_key":"k2"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := load(local, env(nil), Overrides{}); err != nil || cfg.Provider != "ollama" {
		t.Fatalf("local server abandoned: %v %+v", err, cfg)
	}
}

// Everything that is the user's fault in a config file must carry
// ErrBadConfig, because that is what decides exit 52. Matching on the
// wording of the message instead put the exit code one rephrasing away
// from breaking.
func TestBadConfigIsTyped(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "config.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	keyed := env(map[string]string{"ANTHROPIC_API_KEY": "k"})
	cases := []struct {
		name string
		body string
		ov   Overrides
	}{
		{"malformed json", `{"model": `, Overrides{}},
		{"unknown field", `{"nosuchkey": 1}`, Overrides{}},
		{"unknown provider", `{"provider": "nosuch"}`, Overrides{}},
		{"bad provider type", `{"providers": {"weird": {"type": "grpc"}}}`, Overrides{Provider: "weird"}},
		{"openai without a model", `{"providers": {"o": {"type": "openai", "api_key": "k"}}}`, Overrides{Provider: "o"}},
		{"bad effort", `{"effort": "ultra"}`, Overrides{}},
		{"bad theme", `{"theme": "purple"}`, Overrides{}},
		{"negative price", `{"prices": {"m": {"input": -1}}}`, Overrides{}},
		{"empty price entry", `{"prices": {"m": {}}}`, Overrides{}},
		{"bad permission rule", `{"permissions": {"allow": ["bash("]}}`, Overrides{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := load(write(c.body), keyed, c.ov)
			if err == nil {
				t.Fatal("want an error")
			}
			if !errors.Is(err, ErrBadConfig) {
				t.Fatalf("err = %v, want it to wrap ErrBadConfig", err)
			}
			// A missing key is a different thing and exits differently.
			if errors.Is(err, ErrNoCredentials) {
				t.Fatalf("err = %v, should not read as missing credentials", err)
			}
		})
	}
	// The counter-case: a fine file with no key is not a bad config.
	if _, err := load(write(`{}`), env(nil), Overrides{}); err == nil || errors.Is(err, ErrBadConfig) {
		t.Fatalf("err = %v, want ErrNoCredentials only", err)
	}
}

// The same bad value typed as a flag is a usage error (exit 42), named
// after the flag, not "bad configuration" (exit 52) -- the file is fine.
func TestBadFlagValueIsNotBadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	keyed := env(map[string]string{"ANTHROPIC_API_KEY": "k"})
	for _, c := range []struct {
		ov   Overrides
		flag string
	}{
		{Overrides{Provider: "nosuch"}, "--provider: "},
		{Overrides{Theme: "purple"}, "--theme: "},
		{Overrides{Effort: "ultra"}, "--effort: "},
	} {
		_, err := load(path, keyed, c.ov)
		if !errors.Is(err, ErrBadOverride) || errors.Is(err, ErrBadConfig) {
			t.Errorf("%+v: err = %v, want ErrBadOverride only", c.ov, err)
			continue
		}
		if !strings.HasPrefix(err.Error(), c.flag) {
			t.Errorf("err = %q, want it to start with %q", err, c.flag)
		}
	}
}

// hooks.limits is read from the same object as the hooks and validated
// on load, so a bad figure is an error at start rather than a surprise
// on the first tool call.
func TestHookLimitsLoadAndValidate(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"hooks":{"pre_tool":[{"command":"./check.sh"}],"limits":{"timeout":3,"per_event":5}}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(p, env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Hooks.For("pre_tool")) != 1 || cfg.Hooks.Limits.Timeout != 3 || cfg.Hooks.Limits.PerEvent != 5 {
		t.Fatalf("hooks = %+v", cfg.Hooks)
	}
	if d := cfg.Hooks.Limits.WithDefaults(); d.Output == 0 || d.ProjectTimeout == 0 {
		t.Fatalf("unset limits did not default: %+v", d)
	}
	os.WriteFile(p, []byte(`{"hooks":{"limits":{"timeout":-1}}}`), 0o600)
	_, err = load(p, env(map[string]string{"ANTHROPIC_API_KEY": "k"}), Overrides{})
	if err == nil || !errors.Is(err, ErrBadConfig) {
		t.Fatalf("err = %v, want ErrBadConfig", err)
	}
}

// Flag beats environment beats file, for every scalar that takes all
// three. The existing precedence test always sets the flag, so the
// environment layer in the middle was only ever checked for base_url:
// dropping the setIf for effort, theme or provider passed the suite.
func TestEnvBeatsFileForEveryScalar(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	file := `{"provider":"anthropic","model":"file-model","effort":"low","theme":"light",
	  "anthropic":{"api_key":"k"},"openai":{"api_key":"k2"}}`
	os.WriteFile(p, []byte(file), 0o600)

	// Environment alone, no flags: every value comes from the environment.
	cfg, err := load(p, env(map[string]string{
		"JANETCODE_PROVIDER": "openai",
		"JANETCODE_MODEL":    "env-model",
		"JANETCODE_EFFORT":   "high",
		"JANETCODE_THEME":    "dark",
	}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openai" {
		t.Errorf("provider = %q, want the environment's", cfg.Provider)
	}
	if cfg.Model != "env-model" {
		t.Errorf("model = %q, want the environment's", cfg.Model)
	}
	if cfg.Effort != "high" {
		t.Errorf("effort = %q, want the environment's", cfg.Effort)
	}
	if cfg.Theme != "dark" {
		t.Errorf("theme = %q, want the environment's", cfg.Theme)
	}

	// Flags on top of the same environment win.
	cfg, err = load(p, env(map[string]string{
		"JANETCODE_PROVIDER": "openai",
		"JANETCODE_MODEL":    "env-model",
		"JANETCODE_EFFORT":   "high",
	}), Overrides{Provider: "anthropic", Model: "flag-model", Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "anthropic" || cfg.Model != "flag-model" || cfg.Effort != "low" {
		t.Fatalf("flags did not win: provider=%q model=%q effort=%q", cfg.Provider, cfg.Model, cfg.Effort)
	}

	// A value only the file has survives both.
	os.WriteFile(p, []byte(file), 0o600)
	cfg, err = load(p, env(map[string]string{"JANETCODE_MODEL": "env-model"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Effort != "low" || cfg.Theme != "light" {
		t.Fatalf("file values lost: effort=%q theme=%q", cfg.Effort, cfg.Theme)
	}
}

// An unusable theme is refused with its name, the way an unusable effort
// already is: silently falling back leaves the user with a colour scheme
// they did not choose and no idea why.
func TestInvalidThemeIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"provider":"anthropic","anthropic":{"api_key":"k"}}`), 0o600)
	_, err := load(p, env(map[string]string{"JANETCODE_THEME": "chartreuse"}), Overrides{})
	if err == nil || !strings.Contains(err.Error(), "chartreuse") {
		t.Fatalf("err = %v", err)
	}
}

// TestSandboxKeyRoundTrip: the sandbox key names a profile the shell
// package knows, survives a write and a reload, and a typo is a config
// error rather than a session that quietly is not sandboxed.
func TestSandboxKeyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"sandbox": "strict"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sandbox != "strict" {
		t.Fatalf("sandbox = %q", cfg.Sandbox)
	}
	// /config sandbox=read-only, saved and read back.
	v, err := ApplyKV(cfg, "sandbox", "read-only")
	if err != nil || v != "read-only" || cfg.Sandbox != "read-only" {
		t.Fatalf("ApplyKV = %v, %v; cfg = %q", v, err, cfg.Sandbox)
	}
	if err := UpdateKey(path, "sandbox", v); err != nil {
		t.Fatal(err)
	}
	cfg, err = load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
	if err != nil || cfg.Sandbox != "read-only" {
		t.Fatalf("after save: sandbox = %q err = %v", cfg.Sandbox, err)
	}
	if _, err := ApplyKV(cfg, "sandbox", "off"); err != nil || cfg.Sandbox != "off" {
		t.Fatalf("off: %v %q", err, cfg.Sandbox)
	}
	if _, err := ApplyKV(cfg, "sandbox", "strictt"); err == nil {
		t.Error("a mistyped profile was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"sandbox": "nonesuch"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{}); err == nil || !errors.Is(err, ErrBadConfig) {
		t.Fatalf("an unknown profile in the file gave %v", err)
	}
	// No key at all means no sandbox, which is the default.
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{}); err != nil || cfg.Sandbox != "" {
		t.Fatalf("default sandbox = %q err = %v", cfg.Sandbox, err)
	}
}

func TestStatusLineIsReadUnderEitherName(t *testing.T) {
	for _, body := range []string{
		`{"status_line":{"command":"date","refresh_interval":5}}`,
		`{"statusLine":{"type":"command","command":"date","refreshInterval":5}}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(path, []byte(body), 0o600)
		cfg, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if cfg.StatusLine == nil || cfg.StatusLine.Command != "date" || cfg.StatusLine.RefreshInterval != 5 {
			t.Fatalf("%s: status line = %+v", body, cfg.StatusLine)
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"statusLine":{"type":"preset","items":["model"]}}`), 0o600)
	if _, err := load(path, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{}); err == nil || !strings.Contains(err.Error(), "only command status lines") {
		t.Fatalf("preset status line: err = %v", err)
	}
}

func TestCompactionPoliciesLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte(`{"compaction_policies":{"deepseek*flash*":{"threshold":48000,"min_floor":6000,"lean_context":true}}}`), 0o644)
	cfg, err := load(p, env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.CompactionPolicies["deepseek*flash*"]
	if got.Threshold != 48000 || got.MinFloor != 6000 || !got.LeanContext {
		t.Fatalf("policy = %+v", got)
	}
	none, err := load(filepath.Join(dir, "missing.json"), env(map[string]string{"ANTHROPIC_API_KEY": "sk"}), Overrides{})
	if err != nil || len(none.CompactionPolicies) != 0 {
		t.Fatalf("default must have no policies: %+v %v", none.CompactionPolicies, err)
	}
}
