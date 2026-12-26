package anthropic

import (
	"context"

	"github.com/xmonader/janetcode/internal/llm"
)

// warmMaxTokens is the output cap of a cache-warming request. The reply is
// thrown away; the request exists only to read the cached prefix and so
// restart its time to live.
const warmMaxTokens = 1

// WarmCache implements llm.CacheWarmer: it sends req with every part of the
// prefix unchanged (system, tools, messages, thinking mode, effort and the
// cache breakpoints) and a tiny output cap, so the read refreshes the
// prompt-cache entry the next real request will use. Any difference in the
// prefix would write a separate entry instead, which is why the request is
// built by the same buildParams as a real one.
//
// Thinking here is adaptive, with no token budget, so a warm never has to
// raise max_tokens above the budget and costs one cache read plus at most
// warmMaxTokens of output. (A manual extended-thinking budget would force
// max_tokens past it and make a warm worth sending only when the cached
// prefix is several times larger; this provider never sends one.)
func (p *Provider) WarmCache(ctx context.Context, req llm.Request) (llm.Usage, error) {
	cfg := p.configFor(req.Model)
	cfg.Effort = p.effortFor(req.Effort)
	params, err := buildParams(req, cfg)
	if err != nil {
		return llm.Usage{}, err
	}
	params.MaxTokens = warmMaxTokens
	client, idx := p.current()
	msg, err := client.Messages.New(ctx, params)
	if err != nil {
		err = mapError(ctx, err)
		if f, ok := keyProblem(err); ok {
			p.ring.Fail(idx, f)
		}
		return llm.Usage{}, err
	}
	resp, err := toResponse(*msg)
	if err != nil {
		return llm.Usage{}, err
	}
	resp.Usage.MarkOffPeak(p.cfg.BaseURL, req.Model)
	return resp.Usage, nil
}
