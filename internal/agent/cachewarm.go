package agent

import (
	"context"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// An Anthropic prompt cache entry lives five minutes from its last use. A
// tool call that runs longer than that (a long build, a test suite, a
// subagent) lets the whole prefix lapse, and the next model call pays to
// write it again. While such a tool runs, a minimal request with the same
// prefix is sent every CacheWarm interval so the entry is read, and its
// clock restarted, before it expires. It is opt-in (cache_warming) because
// each warm is a billed call.

// cacheWarmMaxPerTurn bounds the warms of one turn, so a hung tool cannot
// keep paying for warms for ever.
const cacheWarmMaxPerTurn = 3

// DefaultCacheWarmInterval is the warm interval when the config sets none:
// a minute inside the provider's five-minute lifetime.
const DefaultCacheWarmInterval = 4 * time.Minute

// anthropicCacheLifetime is the lifetime a warm is meant for.
const anthropicCacheLifetime = 5 * time.Minute

// cacheWarmState is the last request that went out and the warms of this
// turn. The snapshot is written on the agent goroutine; the warm goroutine
// only ever reads the copy it was started with.
type cacheWarmState struct {
	mu    sync.Mutex
	prov  llm.CacheWarmer
	model string
	req   llm.Request
	at    time.Time // when that call finished: the cache was last used then
	turn  int       // the turn warms is counting for
	warms int
}

// noteWarmable remembers the request a call just sent, for the warms that may
// follow it. Providers that cannot warm leave nothing to remember.
func (a *Agent) noteWarmable(prov llm.Provider, model string, req llm.Request) {
	if a.CacheWarm <= 0 {
		return
	}
	w, ok := prov.(llm.CacheWarmer)
	a.warm.mu.Lock()
	defer a.warm.mu.Unlock()
	// A provider that states a longer lifetime keeps the entry through any
	// tool call worth warming for: a one-hour cache_ttl, or a server that
	// only speaks the protocol and has a cache of its own.
	if l, stated := prov.(llm.CacheLifetime); !ok || stated && l.CacheLifetime() > anthropicCacheLifetime {
		a.warm.prov = nil
		return
	}
	// The history is edited in place later (dedup, pruning); the warm
	// must send the prefix as it was.
	req.Messages = append([]llm.Message(nil), req.Messages...)
	a.warm.prov, a.warm.model, a.warm.req, a.warm.at = w, model, req, time.Now()
}

// reserveWarm takes one of the turn's warms, false when they are spent.
func (a *Agent) reserveWarm() bool {
	a.warm.mu.Lock()
	defer a.warm.mu.Unlock()
	if a.warm.turn != a.turnN {
		a.warm.turn, a.warm.warms = a.turnN, 0
	}
	if a.warm.warms >= cacheWarmMaxPerTurn {
		return false
	}
	a.warm.warms++
	return true
}

// startCacheWarm begins warming the cache for the tools about to run and
// returns the function that ends it, which the caller must call as soon as
// the tools are done. The first warm is due CacheWarm after the cache was
// last used (the end of the model call that asked for the tools), the next
// ones every CacheWarm after that. The returned function cancels a warm in
// flight and waits for the goroutine, so no warm outlives its tool and its
// usage is billed before the turn goes on.
func (a *Agent) startCacheWarm(ctx context.Context) func() {
	noop := func() {}
	if a.CacheWarm <= 0 {
		return noop
	}
	a.warm.mu.Lock()
	prov, model, req, at := a.warm.prov, a.warm.model, a.warm.req, a.warm.at
	a.warm.mu.Unlock()
	if prov == nil {
		return noop
	}
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delay := a.CacheWarm - time.Since(at)
		if delay < 0 {
			delay = 0
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-timer.C:
			}
			// A warm is a billed call: none past a cap on spend.
			if _, over := a.overBudget(); over || a.Spend.Check() != nil || !a.reserveWarm() {
				return
			}
			u, err := prov.WarmCache(wctx, req)
			if err != nil {
				// A failed warm is not worth a second try: the cache
				// may simply lapse, as it would have without one.
				a.debugf("cache warm failed: %v", err)
				return
			}
			a.debugf("cache warm: %+v", u)
			a.touchCache(time.Now())
			a.addSideUsage(model, u)
			a.chargeBudget(model, u)
			a.chargeSpend(model, &llm.Response{Usage: u})
			timer.Reset(a.CacheWarm)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
