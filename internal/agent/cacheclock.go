package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// When the prompt cache was last used and what it held, so two things can
// be said before the money is spent rather than after (cachestat.go): that
// the cache has expired, or that a model or effort switch leaves nothing
// cached, and the next message re-sends the whole conversation. The same
// clock gates the cold prune (coldprune.go).

// cacheTTLUnknown is taken as the cache lifetime of a provider that does
// not state one: automatic prefix caches keep an entry for minutes to an
// hour, and both uses of the clock want the cache certainly gone.
const cacheTTLUnknown = time.Hour

// cacheClock is guarded by Agent.usageMu.
type cacheClock struct {
	used     time.Time // last request that read or wrote the conversation's prefix
	prompt   int       // billed prompt tokens of that call
	model    string
	effort   string
	provider string
	reports  bool      // the endpoint has reported a cache read
	told     time.Time // the used a notice was last given for
}

// noteCacheUse records a successful call over the conversation's prefix.
func (a *Agent) noteCacheUse(prov llm.Provider, model, effort string, u llm.Usage, at time.Time) {
	name := ""
	if prov != nil {
		name = prov.Name()
	}
	a.usageMu.Lock()
	defer a.usageMu.Unlock()
	c := &a.clock
	if c.provider != name {
		c.reports = false
	}
	c.reports = c.reports || u.CacheReadTokens > 0
	c.used, c.model, c.effort, c.provider = at, model, effort, name
	c.prompt = u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// touchCache restarts the cache's lifetime: a warm read it.
func (a *Agent) touchCache(at time.Time) {
	a.usageMu.Lock()
	a.clock.used = at
	a.usageMu.Unlock()
}

// restoreCacheClock sets the clock from a resumed session's log, so a
// session picked up hours later is known to be cold. Called with no turn
// running.
func (a *Agent) restoreCacheClock(ev []session.Event) {
	var c cacheClock
	effort := ""
	for _, e := range ev {
		switch {
		case e.Type == session.TypeRequest:
			if r, err := session.RequestOf(e); err == nil {
				effort = r.Effort
			}
		case e.Type == session.TypeAssistant && e.Usage != nil && (e.Slot == "" || e.Slot == "main"):
			if c.provider != e.Provider {
				c.reports = false
			}
			c.reports = c.reports || e.Usage.CacheReadTokens > 0
			c.used, c.model, c.effort, c.provider = e.Time, e.Model, effort, e.Provider
			c.prompt = e.Usage.InputTokens + e.Usage.CacheReadTokens + e.Usage.CacheWriteTokens
		}
	}
	a.usageMu.Lock()
	a.clock = c
	a.usageMu.Unlock()
}

// cacheLifetime is how long prov keeps a prefix.
func cacheLifetime(prov llm.Provider) time.Duration {
	if l, ok := prov.(llm.CacheLifetime); ok {
		return l.CacheLifetime()
	}
	return cacheTTLUnknown
}

// cacheCold reports whether the prefix the last call used has expired by
// now, and how long ago that call was.
func (a *Agent) cacheCold(now time.Time) (time.Duration, bool) {
	a.usageMu.Lock()
	used := a.clock.used
	a.usageMu.Unlock()
	if used.IsZero() {
		return 0, false
	}
	idle := now.Sub(used)
	return idle, idle > cacheLifetime(a.Settings().Provider)
}

// CacheNotice is one line to show when the next message will re-send a
// large conversation uncached, or "": the cache has expired while the
// session sat idle, or the model (or the effort, on a provider whose cache
// keys on it) was changed. It is said once per loss, never for a small
// context or an endpoint that reports no cache reads. A front-end asks
// between turns; asking is cheap when there is nothing to say.
func (a *Agent) CacheNotice(now time.Time) string {
	if a.Off["cachenotice"] {
		return ""
	}
	a.usageMu.Lock()
	c := a.clock
	a.usageMu.Unlock()
	if c.used.IsZero() || !c.reports || c.told.Equal(c.used) || c.prompt < cacheWasteFloor {
		return ""
	}
	s := a.Settings()
	name := ""
	if s.Provider != nil {
		name = s.Provider.Name()
	}
	var head string
	switch idle, cold := a.cacheCold(now); {
	case c.model != "" && (s.Model != c.model || name != c.provider):
		head = "the new model has nothing cached"
	case s.Effort != c.effort && llm.HonoursEffort(s.Provider, s.Model) && !llm.EffortChangeKeepsCache(s.Provider):
		head = "the new effort may not match the cached prompt"
	case cold:
		head = "the prompt cache expired (idle " + textfmt.Duration(idle.Round(time.Minute)) + ")"
	default:
		return ""
	}
	n := min(c.prompt, a.EstimateTokens())
	if _, cold := a.cacheCold(now); cold && a.ColdPruneOn() {
		// The turn will trim before it sends.
		if saved := a.coldPrunable(); saved >= coldPruneMinTokens {
			n -= saved
		}
	}
	if n < cacheWasteFloor {
		// A history shrunk since (/compact, /clear) has little to lose.
		return ""
	}
	a.usageMu.Lock()
	a.clock.told = c.used
	a.usageMu.Unlock()
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s: the next message re-sends about %s tokens uncached", head, textfmt.Tokens(n))
	u := llm.Usage{InputTokens: n}
	if e, ok := s.Provider.(llm.Endpointed); ok {
		u.MarkOffPeak(e.Endpoint(), s.Model)
	}
	if usd, ok := u.Cost(s.Price); ok && usd > 0 {
		fmt.Fprintf(&sb, " (~%s)", llm.FormatUSD(usd))
	}
	sb.WriteString(" · /compact-fast or /clear makes it smaller")
	return sb.String()
}
