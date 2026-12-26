package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/limitresume"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/quota"
)

// limitState is the wait for a used-up plan window (package limitresume).
// The half-second tick drives it, so it needs no timer of its own.
type limitState struct {
	wait limitresume.Waiter
	// gen voids a quota lookup that was overtaken; asking is one in flight.
	gen    int
	asking bool
}

type limitQuotaMsg struct {
	gen    int
	report quota.Report
}

func (m *model) limitMark() limitresume.Mark {
	mark := limitresume.Mark{
		Provider: m.opts.Provider,
		Model:    m.opts.Agent.Settings().Model,
		Messages: len(m.opts.Agent.MessagesSnapshot()),
	}
	if m.opts.Session != nil {
		mark.Session = m.opts.Session.Meta.ID
	}
	return mark
}

// cancelLimit calls the wait off and reports whether there was one.
func (m *model) cancelLimit() bool {
	asking := m.limit.asking
	m.limit.gen++
	m.limit.asking = false
	return m.limit.wait.Cancel() || asking
}

func (m *model) armLimit(l llm.UsageLimit) {
	key := m.keys.First(keymap.Cancel)
	if key == "" {
		key = "a new message"
	} else {
		key += " or a new message"
	}
	if note := m.limit.wait.Arm(l, m.limitMark(), key); note != "" {
		m.transcript.info(note)
		m.refresh(false)
	}
}

// offerLimitResume is called when a turn fails. A used-up window with a
// known reset starts the wait; anything else ends an earlier one. The
// command, when there is one, asks the provider's quota for the time.
func (m *model) offerLimitResume(err error) tea.Cmd {
	l, ok := llm.UsageLimitOf(err)
	if !ok || !m.opts.Config.LimitResumeEnabled() || !m.opts.Agent.CanContinueFailed() {
		m.cancelLimit()
		return nil
	}
	if !l.Resets.IsZero() {
		m.armLimit(l)
		return nil
	}
	c, cfg := m.opts.Quota, m.opts.Config
	if c == nil || cfg == nil {
		m.cancelLimit()
		return nil
	}
	t, ok := quota.TargetFor(m.opts.Provider, cfg.Providers[m.opts.Provider])
	if !ok {
		m.cancelLimit()
		return nil
	}
	m.limit.gen++
	m.limit.asking = true
	gen, ctx := m.limit.gen, m.life
	return func() tea.Msg { return limitQuotaMsg{gen, c.Fetch(ctx, t)} }
}

func (m *model) limitFromQuota(msg limitQuotaMsg) {
	if msg.gen != m.limit.gen || msg.report.Provider != m.opts.Provider {
		return
	}
	m.limit.asking = false
	now := time.Now()
	if m.limit.wait.Now != nil {
		now = m.limit.wait.Now()
	}
	if l, ok := limitresume.FromQuota(msg.report, now); ok {
		m.armLimit(l)
		return
	}
	m.limit.wait.Cancel()
}

// limitTick carries the turn on when its time has come.
func (m *model) limitTick() tea.Cmd {
	if !m.limit.wait.Pending() {
		return nil
	}
	if !m.opts.Config.LimitResumeEnabled() {
		m.cancelLimit()
		return nil
	}
	// A dialog or a side job holds it back; it does not lose it.
	idle := !m.turn.running && m.mode() == modePrompt
	switch m.limit.wait.Check(m.limitMark(), idle) {
	case limitresume.Left:
		m.transcript.info("the session changed: not continuing when the limit resets")
		m.refresh(false)
	case limitresume.Due:
		return m.continueAfterLimit()
	}
	return nil
}

// continueAfterLimit runs the failed turn on as /recover does, under the
// permission mode in force now.
func (m *model) continueAfterLimit() tea.Cmd {
	m.transcript.info("the usage limit has reset: continuing the turn")
	m.startTurn("thinking")
	ctx, cancel := context.WithCancel(m.life)
	m.turn.cancel = cancel
	ag, send, queue := m.opts.Agent, m.send, m.queue
	m.repin()
	m.refresh(false)
	go func() {
		send(agentDoneMsg{err: ag.ContinueFailed(ctx, queue.push)})
	}()
	return m.spinner.Tick
}
