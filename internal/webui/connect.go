package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/settingsapply"
)

// /connect in the browser: the terminal's connect dialog as one form.
// The page lists the providers, asks the chosen one what it serves with
// the key typed in, and connects: the agent switches onto the new client
// and the choice is written to the config file, as the TUI does. A first
// run with no key at all opens here instead of refusing to start.

// connectRemedies word the advice for the form the reader is looking at:
// the key field is right above the message.
var connectRemedies = llm.Remedies{Key: "above", Model: "from the list"}

type connectProvider struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Type  string `json:"type"`
	URL   string `json:"url"`
	// HasKey says a key is already configured, so the key field may be
	// left empty. The key itself never goes to the page.
	HasKey     bool `json:"has_key"`
	NeedsKey   bool `json:"needs_key"`
	Configured bool `json:"configured"`
	// Connected marks the provider the session is talking to now, Default
	// the one a new session starts on, KeyEnv the environment variable its
	// key is read from (the key itself never goes to the page).
	Connected bool   `json:"connected"`
	Default   bool   `json:"default"`
	KeyEnv    string `json:"key_env,omitempty"`
	// Keys is how many are saved. RemoveBlocked says why a configured
	// provider cannot be removed; empty when it can.
	Keys          int    `json:"keys,omitempty"`
	RemoveBlocked string `json:"remove_blocked,omitempty"`
}

type connectRequest struct {
	Action string `json:"action"` // "models", "test", "connect" or "remove"
	Name   string `json:"name"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Keys   string `json:"keys"`
	Model  string `json:"model"`
	// KeyEnv reads the key from this environment variable instead of
	// Keys; the config file then stores the name, not the secret.
	KeyEnv string `json:"key_env"`
	// MakeDefault false saves the provider without making it the one new
	// sessions start on. Absent means true, as connecting always did.
	MakeDefault *bool `json:"make_default"`
}

type connectModel struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Context int    `json:"context,omitempty"`
}

func (s *server) connectAPI(w http.ResponseWriter, r *http.Request) {
	cfg := s.opts.Config
	if cfg == nil || s.opts.Build == nil {
		http.Error(w, "connecting is not available in this session", http.StatusNotImplemented)
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{"providers": s.connectProviders(), "current": s.provider(), "config": perm.ShortenHome(s.opts.ConfigPath)})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	var req connectRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if req.Action == "remove" {
		note, err := s.removeProvider(req.Name)
		if err != nil {
			writeJSON(w, map[string]any{"error": llm.Explanation{Reason: err.Error()}})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "note": note})
		return
	}
	next, p, err := s.connectConfig(req)
	if err != nil {
		writeJSON(w, map[string]any{"error": llm.Explanation{Reason: err.Error()}})
		return
	}
	switch req.Action {
	case "models":
		models, err := s.listConnectModels(r.Context(), next)
		if err != nil {
			writeJSON(w, map[string]any{"error": llm.Explain(err, providerDisplayName(req.Name), connectRemedies)})
			return
		}
		writeJSON(w, map[string]any{"models": models})
	case "test":
		// Reaches the provider with the key as typed and saves nothing.
		models, err := s.listConnectModels(r.Context(), next)
		if err != nil {
			writeJSON(w, map[string]any{"error": llm.Explain(err, providerDisplayName(req.Name), connectRemedies)})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "models": len(models), "note": fmt.Sprintf("Connection works · %d models", len(models))})
	case "connect":
		note, err := s.applyConnect(next, req.Name, p, strings.TrimSpace(req.Model), req.MakeDefault == nil || *req.MakeDefault)
		if err != nil {
			writeJSON(w, map[string]any{"error": llm.Explain(err, providerDisplayName(req.Name), connectRemedies)})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "note": note})
	default:
		http.Error(w, "action is models, test, connect or remove", http.StatusBadRequest)
	}
}

// connectProviders is the providers that have a key first, then every
// other preset. The page adds the two custom kinds.
func (s *server) connectProviders() []connectProvider {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	cfg := s.opts.Config
	var out []connectProvider
	var names []string
	for n := range cfg.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := cfg.Providers[n]
		// The loader puts a keyless default in Providers on a machine
		// with no config; that is a preset, not something the user set up.
		if _, preset := config.FindPreset(n); preset && !usable(p) {
			continue
		}
		label := n
		if pre, ok := config.FindPreset(n); ok {
			label = pre.Label
		}
		blocked := ""
		if s.opts.ConfigPath == "" {
			blocked = "there is no config file to remove it from"
		} else if err := cfg.RemoveRefusal(n, s.provider()); err != nil {
			blocked = err.Error()
		}
		out = append(out, connectProvider{Name: n, Label: label, Type: p.Type, URL: p.BaseURL,
			HasKey: len(p.Keys()) > 0, NeedsKey: p.NeedsKey(), Configured: true,
			Connected: n == s.provider(), Default: n == cfg.Provider, KeyEnv: p.KeyEnv,
			Keys: len(p.Keys()), RemoveBlocked: blocked})
	}
	for _, pre := range config.Presets {
		p, ok := cfg.Providers[pre.Name]
		if ok && usable(p) {
			continue
		}
		if !ok {
			p = config.Provider{Type: pre.Type, BaseURL: pre.BaseURL}
		}
		out = append(out, connectProvider{Name: pre.Name, Label: pre.Label, Type: p.Type, URL: p.BaseURL, NeedsKey: p.NeedsKey()})
	}
	return out
}

// usable reports a provider entry that can be talked to as it is.
func usable(p config.Provider) bool { return len(p.Keys()) > 0 || !p.NeedsKey() }

// removeProvider deletes a saved provider and its keys. It refuses while
// a turn runs, as connecting does: the turn may be on a model that goes.
func (s *server) removeProvider(name string) (string, error) {
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if running {
		return "", errors.New("wait for the current turn to finish, then remove it")
	}
	s.cfgMu.Lock()
	cleared, err := settingsapply.RemoveProvider(s.opts.Config, s.opts.Agent, s.opts.ConfigPath, name, s.provider())
	s.cfgMu.Unlock()
	if err != nil {
		return "", err
	}
	// The model menu's list still names it.
	s.modelsMu.Lock()
	s.modelsCache = nil
	s.modelsMu.Unlock()
	note := settingsapply.RemovedNote(name, cleared)
	s.notice(note)
	s.emitStatus()
	return note, nil
}

// connectConfig is a copy of the config with the form's provider selected,
// and that provider as it will be saved. An empty key field keeps the
// keys the provider already has.
func (s *server) connectConfig(req connectRequest) (*config.Config, config.Provider, error) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	cfg := s.opts.Config
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if name == "" || strings.ContainsAny(name, " \t/\\") {
		return nil, config.Provider{}, errors.New("give the provider a short name without spaces")
	}
	p, ok := cfg.Providers[name]
	if !ok {
		if pre, found := config.FindPreset(name); found {
			p = config.Provider{Type: pre.Type, BaseURL: pre.BaseURL}
		}
	}
	if t := strings.TrimSpace(req.Type); t != "" {
		p.Type = t
	}
	if !config.KnownType(p.Type) {
		return nil, p, errors.New("pick a provider, or say whether a custom server is OpenAI- or Anthropic-compatible")
	}
	u := strings.TrimRight(strings.TrimSpace(req.URL), "/")
	if u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return nil, p, errors.New("the base URL must start with http:// or https://")
	}
	if p.Type == "openai" && u == "" {
		return nil, p, errors.New("an OpenAI-compatible server needs a base URL")
	}
	p.BaseURL = u
	if env := strings.TrimSpace(req.KeyEnv); env != "" {
		if err := p.UseEnvKey(env, os.Getenv); err != nil {
			return nil, p, err
		}
	} else if keys := strings.FieldsFunc(req.Keys, func(r rune) bool { return strings.ContainsRune(", \n\t;", r) }); len(keys) > 0 {
		p.SetKeys(keys)
		p.KeyEnv = ""
	} else if len(p.Keys()) == 0 && p.NeedsKey() {
		return nil, p, errors.New("this provider needs an API key")
	}
	next := *cfg
	next.Providers = map[string]config.Provider{}
	for k, v := range cfg.Providers {
		next.Providers[k] = v
	}
	next.Provider, next.Providers[name] = name, p
	next.Model = strings.TrimSpace(req.Model)
	return &next, p, nil
}

func (s *server) listConnectModels(ctx context.Context, cfg *config.Config) ([]connectModel, error) {
	prov, err := s.opts.Build(cfg)
	if err != nil {
		return nil, err
	}
	lister, ok := prov.(llm.ModelLister)
	if !ok {
		return []connectModel{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, err := lister.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]connectModel, 0, len(models))
	s.mu.Lock()
	s.connectMeta = map[string]llm.ModelInfo{}
	for _, mi := range models {
		s.connectMeta[mi.ID] = mi
		name := ""
		if mi.Name != mi.ID {
			name = mi.Name
		}
		out = append(out, connectModel{ID: mi.ID, Name: name, Context: mi.ContextWindow})
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// applyConnect switches the agent onto the new provider and saves the
// choice. It refuses while a turn runs: the turn holds the old client.
func (s *server) applyConnect(next *config.Config, name string, p config.Provider, model string, makeDefault bool) (string, error) {
	if model == "" {
		return "", errors.New("pick a model, or type its id")
	}
	s.mu.Lock()
	running := s.running
	mi, known := s.connectMeta[model]
	s.mu.Unlock()
	if running {
		return "", errors.New("wait for the current turn to finish, then connect")
	}
	if err := settingsapply.Allowed(s.opts.Config, name, p.Type, model); err != nil {
		return "", err
	}
	prov, err := s.opts.Build(next)
	if err != nil {
		return "", err
	}
	s.cfgMu.Lock()
	*s.opts.Config = *next
	s.setProvider(name)
	if known && s.opts.ConfigPath != "" {
		meta := config.MetaOf(mi)
		// A new map rather than a write into the old one, which copies
		// of the config taken for another request still share.
		models := make(map[string]config.ModelMeta, len(s.opts.Config.Models)+1)
		for k, v := range s.opts.Config.Models {
			models[k] = v
		}
		models[model] = meta.Keeping(models[model])
		s.opts.Config.Models = models
		if err := config.SaveModelMeta(s.opts.ConfigPath, model, meta); err != nil {
			s.errf("saving what %s said about %s: %v", name, model, err)
		}
	}
	settingsapply.SwitchModel(s.opts.Config, s.opts.Agent, model, prov)
	s.cfgMu.Unlock()
	note := fmt.Sprintf("Connected to %s · %s", name, model)
	if s.opts.ConfigPath != "" {
		save := config.Update
		if !makeDefault {
			save = config.UpdateProvider
		}
		if err := save(s.opts.ConfigPath, name, p, model); err != nil {
			s.errf("connected, but saving the config failed: %v", err)
		} else {
			note += " · saved to " + perm.ShortenHome(s.opts.ConfigPath)
		}
	}
	s.notice(note)
	s.emit(envelope{Type: "hello", Hello: ptr(s.hello())})
	s.emitStatus()
	return note, nil
}

func (s *server) connected() bool {
	return s.opts.Agent == nil || s.opts.Agent.Settings().Provider != nil
}
