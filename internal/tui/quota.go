package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/quota"
)

// quotaEvery is the least time between the status line's own lookups.
const quotaEvery = 5 * time.Minute

// quotaState is what the status line knows of the current provider's plan
// or balance (see /usage for all of them).
type quotaState struct {
	report  quota.Report
	running bool
	// asked, at and spent are the provider last asked, when, and the
	// session's tokens then: an idle session asks again only once a
	// window it showed has reset.
	asked string
	at    time.Time
	spent int
	warn  quota.Warner
}

type quotaMsg struct{ report quota.Report }

type quotaTextMsg struct{ reports []quota.Report }

// pollQuota looks the current provider up, off the UI goroutine, when the
// status line is due a new figure; otherwise it returns nil.
func (m *model) pollQuota() tea.Cmd {
	c, cfg, q := m.opts.Quota, m.opts.Config, &m.quota
	if c == nil || cfg == nil || m.opts.Agent == nil || q.running || !cfg.QuotaStatusEnabled() || quota.Offline() {
		return nil
	}
	name := m.opts.Provider
	t, ok := quota.TargetFor(name, cfg.Providers[name])
	if !ok {
		return nil
	}
	u := m.opts.Agent.UsageSnapshot()
	spent := u.InputTokens + u.OutputTokens + u.CacheReadTokens
	if name == q.asked {
		if time.Since(q.at) < quotaEvery {
			return nil
		}
		reset := false
		for _, w := range q.report.Windows {
			reset = reset || (!w.Resets.IsZero() && time.Now().After(w.Resets))
		}
		if spent == q.spent && !reset {
			return nil
		}
	}
	q.running, q.asked, q.at, q.spent = true, name, time.Now(), spent
	ctx := m.life
	return func() tea.Msg { return quotaMsg{c.Fetch(ctx, t)} }
}

// showQuota takes a lookup's answer: a failure blanks the figure and says
// nothing, since /usage says why when asked.
func (m *model) showQuota(msg quotaMsg) {
	q := &m.quota
	q.running, q.report = false, msg.report
	for _, line := range q.warn.Warnings(msg.report, time.Now()) {
		m.transcript.info("warning: " + line)
	}
	m.refresh(false)
}

// quotaPart is the status line's figure for the current provider.
func (m *model) quotaPart() (string, bool) {
	r := m.quota.report
	if r.Provider != m.opts.Provider {
		return "", false
	}
	s, high := r.Chip()
	if s == "" {
		return "", false
	}
	if high {
		return m.styles.warn.Render(s), true
	}
	return m.styles.faint.Render(s), false
}

// usageQuota asks every provider that can be asked, for /usage.
func (m *model) usageQuota() tea.Cmd {
	c := m.opts.Quota
	if c == nil {
		return nil
	}
	targets := quota.Targets(m.opts.Config, m.opts.Provider)
	if len(targets) == 0 {
		return nil
	}
	ctx := m.life
	return func() tea.Msg { return quotaTextMsg{c.FetchAll(ctx, targets)} }
}

func (m *model) showQuotaText(msg quotaTextMsg) {
	for _, r := range msg.reports {
		if r.Provider == m.opts.Provider {
			m.quota.report = r
		}
	}
	m.transcript.info("plan and balance\n" + quota.Text(msg.reports, time.Now()))
	m.refresh(false)
}
