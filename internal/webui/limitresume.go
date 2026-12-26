package webui

import (
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/limitresume"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/quota"
)

// limitState is the wait for a used-up plan window (package limitresume).
// A ticker runs only while something waits. mu may be held while taking
// server.mu, never the other way round.
type limitState struct {
	mu   sync.Mutex
	wait limitresume.Waiter
	// gen voids a quota lookup that was overtaken; asking is one in flight.
	gen     int
	asking  bool
	ticking bool
}

const limitEvery = 500 * time.Millisecond

const limitCancelKey = "Esc in the message box or a new message"

func (s *server) limitResumeOn() bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.opts.Config.LimitResumeEnabled()
}

func (s *server) limitMark() limitresume.Mark {
	mark := limitresume.Mark{
		Provider: s.provider(),
		Model:    s.opts.Agent.Settings().Model,
		Messages: len(s.opts.Agent.MessagesSnapshot()),
	}
	if sess := s.sess(); sess != nil {
		mark.Session = sess.Meta.ID
	}
	return mark
}

// cancelLimit calls the wait off and reports whether there was one.
func (s *server) cancelLimit() bool {
	l := &s.limit
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.asking
	l.gen++
	l.asking = false
	status := l.wait.Status()
	if !l.wait.Cancel() {
		return was
	}
	// The countdown goes with the wait.
	s.mu.Lock()
	if s.status == status {
		s.status = ""
	}
	s.mu.Unlock()
	return true
}

// offerLimitResume is called when a turn fails. A used-up window with a
// known reset starts the wait; anything else ends an earlier one.
func (s *server) offerLimitResume(err error) {
	ag := s.opts.Agent
	lim, ok := llm.UsageLimitOf(err)
	if !ok || ag == nil || !s.limitResumeOn() || !ag.CanContinueFailed() {
		s.cancelLimit()
		return
	}
	if !lim.Resets.IsZero() {
		s.limit.mu.Lock()
		gen := s.limit.gen
		s.limit.mu.Unlock()
		s.armLimit(lim, gen)
		return
	}
	// No time in the refusal: the provider's quota may know it.
	c, name := s.opts.Quota, s.provider()
	var t quota.Target
	ok = false
	s.cfgMu.RLock()
	if c != nil && s.opts.Config != nil {
		t, ok = quota.TargetFor(name, s.opts.Config.Providers[name])
	}
	s.cfgMu.RUnlock()
	if !ok {
		s.cancelLimit()
		return
	}
	s.limit.mu.Lock()
	s.limit.gen++
	s.limit.asking = true
	gen := s.limit.gen
	s.limit.mu.Unlock()
	go func() {
		r := c.Fetch(s.life, t)
		now := time.Now()
		s.limit.mu.Lock()
		if s.limit.wait.Now != nil {
			now = s.limit.wait.Now()
		}
		s.limit.mu.Unlock()
		if found, ok := limitresume.FromQuota(r, now); ok && name == s.provider() {
			s.armLimit(found, gen)
			s.emitStatus()
		}
		s.limit.mu.Lock()
		if s.limit.gen == gen {
			s.limit.asking = false
		}
		s.limit.mu.Unlock()
	}()
}

// armLimit starts the wait, unless it was called off or a turn has begun
// since gen was read.
func (s *server) armLimit(lim llm.UsageLimit, gen int) {
	l := &s.limit
	l.mu.Lock()
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if l.gen != gen || running {
		l.mu.Unlock()
		return
	}
	note := l.wait.Arm(lim, s.limitMark(), limitCancelKey)
	status := l.wait.Status()
	start := l.wait.Pending() && !l.ticking
	l.ticking = l.ticking || start
	l.mu.Unlock()
	if note != "" {
		s.notice(note)
	}
	if status != "" {
		s.statusSet(status)
	}
	if start {
		go s.watchLimit()
	}
}

func (s *server) watchLimit() {
	t := time.NewTicker(limitEvery)
	defer t.Stop()
	for {
		select {
		case <-s.life.Done():
			return
		case <-t.C:
			if !s.limitTick() {
				return
			}
		}
	}
}

// limitTick redraws the countdown, or carries the turn on when its time
// has come. It reports whether the wait goes on.
func (s *server) limitTick() bool {
	on := s.limitResumeOn()
	if !on {
		s.cancelLimit()
	}
	l := &s.limit
	l.mu.Lock()
	if !l.wait.Pending() {
		l.ticking = false
		l.mu.Unlock()
		if !on {
			s.emitStatus()
		}
		return false
	}
	// A prompt on screen or other work holds it back; it does not lose it.
	s.mu.Lock()
	idle := !s.running && s.pending == nil && s.asking == nil && s.secreting == nil
	s.mu.Unlock()
	before := l.wait.Status()
	verdict := l.wait.Check(s.limitMark(), idle)
	status := l.wait.Status()
	if verdict != limitresume.Waiting {
		l.ticking = false
	}
	l.mu.Unlock()
	switch verdict {
	case limitresume.Left:
		s.statusSet("")
		s.notice("the session changed: not continuing when the limit resets")
		s.emitStatus()
		return false
	case limitresume.Due:
		s.continueAfterLimit()
		return false
	}
	s.mu.Lock()
	changed := idle && s.status != status && status != ""
	if changed {
		s.status = status
	}
	s.mu.Unlock()
	if changed || status != before {
		s.emitStatus()
	}
	return true
}

// continueAfterLimit runs the failed turn on as /recover does, under the
// permission mode in force now.
func (s *server) continueAfterLimit() {
	ctx, ok := s.begin("thinking")
	if !ok {
		return
	}
	s.statusSet("")
	s.notice("the usage limit has reset: continuing the turn")
	s.cacheNotice()
	s.add(entry{Kind: "thinking"})
	s.emitStatus()
	ag := s.opts.Agent
	go func() {
		s.finish(ag.ContinueFailed(ctx, s.apply))
	}()
}
