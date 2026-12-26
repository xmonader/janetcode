package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/llm/anthropic"
	"github.com/xmonader/janetcode/internal/llm/gemini"
	"github.com/xmonader/janetcode/internal/llm/openai"
	"github.com/xmonader/janetcode/internal/llm/opencode"
	"github.com/xmonader/janetcode/internal/llm/responses"
)

// buildProvider constructs the backend selected by cfg.Provider.
// providerPool builds one backend per configured provider and keeps it,
// so a session can send work to more than one model without rebuilding a
// client for every call.
type providerPool struct {
	cfg *config.Config
	mu  sync.Mutex
	by  map[string]llm.Provider
}

func newProviderPool(cfg *config.Config, active llm.Provider) *providerPool {
	if cfg != nil && cfg.Listed == nil {
		cfg.Listed = &config.ModelLists{}
	}
	p := &providerPool{cfg: cfg, by: map[string]llm.Provider{}}
	if active != nil && cfg != nil && cfg.Provider != "" {
		p.by[cfg.Provider] = active
	}
	return p
}

// For resolves a model name to the backend that serves it. The name is
// returned as well, so the caller records what actually ran.
func (p *providerPool) For(model string) (llm.Provider, string, error) {
	if p == nil || p.cfg == nil {
		return nil, "", fmt.Errorf("no providers are configured")
	}
	name, ok := p.cfg.RouteFor(model)
	if !ok {
		return nil, "", fmt.Errorf("no configured provider serves %q; add one with /connect, or route it in the config", model)
	}
	return p.on(name, model)
}

// Named is For for a name a person said, a subagent's model: it finds the
// configured model meant, or says why not. For stays as it is for the
// names the config itself holds.
func (p *providerPool) Named(said string) (llm.Provider, string, error) {
	if p == nil || p.cfg == nil {
		return nil, "", fmt.Errorf("no providers are configured")
	}
	if _, _, ref := config.OpenCodeModelRef(said); ref {
		return p.For(said)
	}
	name, model, err := p.cfg.ResolveModelName(context.Background(), said, p.list)
	if err != nil {
		return nil, "", err
	}
	return p.on(name, model)
}

// list asks one configured provider which models it serves.
func (p *providerPool) list(ctx context.Context, name string) ([]string, error) {
	prov, err := p.backend(name)
	if err != nil {
		return nil, err
	}
	lister, ok := prov.(llm.ModelLister)
	if !ok {
		return nil, nil
	}
	infos, err := lister.ListModels(ctx)
	return llm.ModelIDs(infos), err
}

// on is the backend named name, to run model on. The managed policy is
// checked here, where every switch to another model passes.
func (p *providerPool) on(name, model string) (llm.Provider, string, error) {
	if _, bare, ref := config.OpenCodeModelRef(model); ref {
		model = bare
	}
	if pol := p.cfg.Managed; !pol.ModelAllowed(model) {
		return nil, "", pol.Refusal(fmt.Sprintf("model %q", model))
	} else if !pol.ProviderAllowed(name, p.cfg.Providers[name].Type) {
		return nil, "", pol.Refusal(fmt.Sprintf("provider %q", name))
	}
	prov, err := p.backend(name)
	if err != nil {
		return nil, "", fmt.Errorf("%s (for model %s): %w", name, model, err)
	}
	return prov, model, nil
}

// backend builds the provider named name once and keeps it.
func (p *providerPool) backend(name string) (llm.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prov, ok := p.by[name]; ok {
		return prov, nil
	}
	// Build the named provider by copying the config with it selected.
	sub := *p.cfg
	sub.Provider = name
	prov, err := buildProvider(&sub)
	if err != nil {
		return nil, err
	}
	p.by[name] = prov
	return prov, nil
}

func buildProvider(cfg *config.Config) (llm.Provider, error) {
	p := cfg.Active()
	// op:// references become values here, at use, and only in memory.
	keys, err := p.ResolvedKeys()
	if err != nil {
		return nil, fmt.Errorf("provider %s: %w", cfg.Provider, err)
	}
	if config.IsOpenCode(cfg.Provider) {
		preset, _ := config.FindPreset(cfg.Provider)
		return opencode.New(opencode.Config{Name: preset.Name, BaseURL: p.BaseURL, APIKeys: keys, Thinking: cfg.ThinkingEnabled(), HideThinking: !cfg.ThinkingShown(), Effort: cfg.Effort, Limits: cfg.StreamLimits()})
	}
	switch p.Type {
	case "anthropic":
		return anthropic.New(anthropic.Config{
			APIKeys:      keys,
			BaseURL:      p.BaseURL,
			Bearer:       p.Bearer(),
			Thinking:     cfg.ThinkingEnabled(),
			HideThinking: !cfg.ThinkingShown(),
			Effort:       cfg.Effort,
			Limits:       cfg.StreamLimits(),

			SessionAffinityHeader: p.SessionAffinityHeader,
			CacheTTL:              cfg.EffectiveCacheTTL(),
		})
	case config.TypeOpenAI:
		return openai.New(openai.Config{
			APIKeys: keys,
			BaseURL: p.BaseURL,
			Name:    cfg.Provider,
			Limits:  cfg.StreamLimits(),

			SessionAffinityHeader: p.SessionAffinityHeader,
			DisableThinking:       !cfg.ThinkingEnabled(),
		})
	case config.TypeGemini:
		return gemini.New(gemini.Config{
			APIKeys:  keys,
			BaseURL:  p.BaseURL,
			Name:     cfg.Provider,
			Thoughts: cfg.ThinkingShown(),
			Limits:   cfg.StreamLimits(),

			SessionAffinityHeader: p.SessionAffinityHeader,
		})
	case config.TypeResponses:
		return responses.New(responses.Config{
			APIKeys:  keys,
			BaseURL:  p.BaseURL,
			Name:     cfg.Provider,
			Thoughts: cfg.ThinkingShown(),
			Limits:   cfg.StreamLimits(),

			SessionAffinityHeader: p.SessionAffinityHeader,
		})
	}
	return nil, fmt.Errorf("%w: provider %q has unknown type %q", config.ErrBadConfig, cfg.Provider, p.Type)
}
