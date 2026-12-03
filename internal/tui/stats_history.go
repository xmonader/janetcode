package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/usagehist"
)

// statsHistTimeout bounds one history run. The per-file cache makes a
// repeat run cheap; this is the ceiling for the first one over a very
// large sessions directory, after which what was read is shown as partial.
const statsHistTimeout = 30 * time.Second

const statsHistLoading = "stats history: reading saved sessions…"

// statsHistMsg is the finished history, or why there is none.
type statsHistMsg struct {
	scope string
	rep   usagehist.Report
	err   error
}

// statsHistoryCommand is /stats history [all]: what this folder's saved
// sessions (or every folder's) spent per day and per month. Reading the
// logs happens in a command, off the UI goroutine; the status line says
// so until the answer arrives.
func (m *model) statsHistoryCommand(args []string) tea.Cmd {
	scope, cwd := "this folder", m.opts.Cwd
	if len(args) > 0 {
		if len(args) > 1 || !strings.EqualFold(args[0], "all") {
			m.transcript.errorf("use /stats history [all]")
			return nil
		}
		scope, cwd = "all folders", ""
	}
	if m.statsBusy {
		m.note("stats history is still loading")
		return nil
	}
	dir := ""
	if m.opts.Session != nil {
		dir = dirOf(m.opts.Session)
	} else if d, err := session.Dir(); err == nil {
		dir = d
	}
	if dir == "" {
		m.transcript.errorf("no sessions directory")
		return nil
	}
	m.statsBusy = true
	m.note(statsHistLoading)
	life := m.life
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, statsHistTimeout)
		defer cancel()
		rep, err := usagehist.Load(ctx, dir, cwd, statsCachePath(), time.Now())
		return statsHistMsg{scope: scope, rep: rep, err: err}
	}
}

// statsCachePath is where per-session totals are kept between runs; empty
// (no cache) when the user cache directory cannot be found.
func statsCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "janetcode", "stats-history.json")
}

// showStatsHistory handles the finished run.
func (m *model) showStatsHistory(msg statsHistMsg) {
	m.statsBusy = false
	if m.status == statsHistLoading {
		m.note("")
	}
	if msg.err != nil {
		m.transcript.errorf("stats history: %v", msg.err)
		return
	}
	price := func(model string) *llm.Price {
		if m.opts.Agent == nil {
			return nil
		}
		return m.opts.Agent.PriceOf(model)
	}
	m.transcript.info(formatStatsHistory(msg.scope, msg.rep, price))
}

// formatStatsHistory lays the report out as two small tables.
func formatStatsHistory(scope string, rep usagehist.Report, price func(string) *llm.Price) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "usage history · %s · %s", scope, textfmt.Plural(rep.Files, "saved session"))
	if rep.Partial {
		sb.WriteString(" (partial: the run was cut short)")
	}
	if len(rep.Months) == 0 {
		sb.WriteString("\nno recorded usage yet")
		return sb.String()
	}
	table := func(title, keyHead string, rows []usagehist.Bucket) {
		fmt.Fprintf(&sb, "\n%s\n  %-10s %5s %6s %5s %7s %7s  %s", title, keyHead, "sess", "turns", "msgs", "in", "out", "cost")
		if len(rows) == 0 {
			sb.WriteString("\n  nothing in this window")
			return
		}
		for _, b := range rows {
			fmt.Fprintf(&sb, "\n  %-10s %5d %6d %5d %7s %7s  %s", b.Key, b.Sessions, b.Turns, b.Messages,
				textfmt.Tokens(b.Usage.InputTokens), textfmt.Tokens(b.Usage.OutputTokens), costCell(b.Cost(price)))
		}
	}
	table(fmt.Sprintf("per day (last %d days)", usagehist.DayWindow), "day", rep.Days)
	table("per month", "month", rep.Months)
	sb.WriteString("\ncost: exact when the provider reported it, est. when priced from the rate table, unpriced when neither is known")
	return sb.String()
}

// costCell says what a bucket cost, and how sure that is.
func costCell(c usagehist.Cost) string {
	switch {
	case c.Unpriced && c.USD == 0:
		return "unpriced"
	case c.Unpriced:
		return llm.FormatUSD(c.USD) + "+ unpriced"
	case c.Estimated:
		return llm.FormatUSD(c.USD) + " est."
	}
	return llm.FormatUSD(c.USD)
}
