package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The per-turn cost lived only in the status text, which the next note
// replaces, and the session's total only behind /cost. The status line
// now keeps the running total in view across turns and notes.
func TestStatusLineKeepsTheSessionCost(t *testing.T) {
	turn := func(text string) *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, text), StopReason: llm.StopEndTurn,
			Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50}}
	}
	h := newHarness(t, turn("one"), turn("two"))
	h.m.width = 140
	if v := plain(h.m.statusView()); strings.Contains(v, "$") {
		t.Fatalf("a cost before any call: %q", v)
	}
	h.m.opts.Agent.Price = &llm.Price{Input: 1, Output: 2} // $ per million
	for _, p := range []string{"first", "second"} {
		h.keys(p)
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
	}
	h.m.note("something else entirely")
	// Two turns of 1000 in and 50 out at $1/$2 per million: $0.0022.
	v := plain(h.m.statusView())
	if !strings.Contains(v, "$0.0022 est.") {
		t.Fatalf("the session total is not on the status line: %q", v)
	}

	h.m.opts.Agent.SetMaxCost(0.0025)
	if v := plain(h.m.statusView()); !strings.Contains(v, "$0.0022 est. of $0.0025") {
		t.Fatalf("the spend is not shown against the budget: %q", v)
	}
}

// A provider-reported price is money spent, not a list-price estimate,
// and is not marked as one.
func TestStatusLineReportedCostIsNotAnEstimate(t *testing.T) {
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50, CostUSD: 0.0125}})
	h.m.width = 140
	h.keys("hi")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	v := plain(h.m.statusView())
	if !strings.Contains(v, "$0.013") || strings.Contains(v, "est.") {
		t.Fatalf("status line = %q", v)
	}
}

// When the line is too narrow for everything, the token counts yield
// before the cost does.
func TestStatusLineCostOutlastsTokenCounts(t *testing.T) {
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50, CostUSD: 0.0125}})
	h.keys("hi")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	h.m.status = ""
	for w := 140; w >= 60; w-- {
		h.m.width = w
		v := plain(h.m.statusView())
		if strings.Contains(v, "↑") && !strings.Contains(v, "$") {
			t.Fatalf("width %d kept the token counts but dropped the cost: %q", w, v)
		}
	}
}

// A width sweep of the order things give way on the status line after a
// turn: the token counts first, then the bar, then the spend, and the
// gauge's "compacts at" wording outlives the token counts. At 110 columns
// the gauge used to collapse to "ctx 10%" to keep the counts.
func TestStatusLineGaugeOutranksTokenCounts(t *testing.T) {
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50, CacheReadTokens: 400, CostUSD: 0.0125}})
	h.keys("hi")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	h.m.status = ""
	for w := 140; w >= 60; w-- {
		h.m.width = w
		v := plain(h.m.statusView())
		if !strings.Contains(v, "ctx") {
			t.Fatalf("width %d: the gauge is gone: %q", w, v)
		}
		if strings.Contains(v, "↑") && !strings.Contains(v, "compacts at") {
			t.Fatalf("width %d kept the token counts over the gauge's figures: %q", w, v)
		}
		if strings.Contains(v, "▰") || strings.Contains(v, "▱") {
			if !strings.Contains(v, "$") {
				t.Fatalf("width %d kept the bar but dropped the cost: %q", w, v)
			}
		}
		if strings.Contains(v, "↑") && !strings.Contains(v, "$") {
			t.Fatalf("width %d kept the token counts but dropped the cost: %q", w, v)
		}
	}
	h.m.width = 110
	if v := plain(h.m.statusView()); !strings.Contains(v, "compacts at") || !strings.Contains(v, "$") {
		t.Fatalf("at 110 columns the gauge and the cost should both be whole: %q", v)
	}
}
