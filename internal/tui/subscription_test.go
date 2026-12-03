package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The per-turn figure is the same kind of number as the session's: on a
// flat-rate plan "$0.012 est." read as a charge next to the "subscription"
// label, found in a live run on zai-coding-plan.
func TestTurnCostOnASubscription(t *testing.T) {
	for _, sub := range []bool{true, false} {
		h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn,
			Usage: llm.Usage{InputTokens: 10_000, OutputTokens: 1_000}})
		ag := h.m.opts.Agent
		if sub {
			ag.Subscription = func(string) bool { return true }
		}
		ag.Price = &llm.Price{Input: 1, Output: 2}
		h.keys("hi")
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
		want := "$0.012 est."
		if sub {
			want = "~$0.012 list"
		}
		if h.m.lastTurn != want {
			t.Fatalf("subscription %v: turn cost = %q, want %q", sub, h.m.lastTurn, want)
		}
	}
}

// subscriptionHarness is a session on a flat-rate coding plan that has
// spent 1M input and 0.5M output tokens; at $1/$2 per million that is
// $2.00 at list price.
func subscriptionHarness(t *testing.T, priced bool) *harness {
	t.Helper()
	h := newHarness(t)
	ag := h.m.opts.Agent
	ag.Subscription = func(string) bool { return true }
	if priced {
		ag.Price = &llm.Price{Input: 1, Output: 2}
	}
	ag.Usage = llm.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}
	return h
}

// A coding plan is paid by the month: "$2.00 est." in the status line
// reads as money spent, which it is not.
func TestStatusLineCostOnASubscription(t *testing.T) {
	got := plain(subscriptionHarness(t, true).m.costPart())
	if got != "subscription · ~$2.00 list" {
		t.Fatalf("priced subscription cost = %q", got)
	}
	got = plain(subscriptionHarness(t, false).m.costPart())
	if got != "subscription" {
		t.Fatalf("unpriced subscription cost = %q", got)
	}
	// A metered provider keeps the figure and its estimate marker.
	h := subscriptionHarness(t, true)
	h.m.opts.Agent.Subscription = nil
	if got := plain(h.m.costPart()); got != "$2.00 est." {
		t.Fatalf("metered cost = %q", got)
	}
	// Before the first call there is nothing to show, subscription or not.
	h = newHarness(t)
	h.m.opts.Agent.Subscription = func(string) bool { return true }
	if got := h.m.costPart(); got != "" {
		t.Fatalf("cost before any call = %q", got)
	}
}

// The ceiling is measured against the list-price equivalent, and the
// status line shows it against the ceiling in the same words.
func TestSubscriptionCostAgainstABudget(t *testing.T) {
	h := subscriptionHarness(t, true)
	h.m.opts.Agent.MaxCostUSD = 5
	if got := plain(h.m.costPart()); got != "subscription · ~$2.00 list of $5.00" {
		t.Fatalf("cost against a budget = %q", got)
	}
}

func TestExitSummaryCostOnASubscription(t *testing.T) {
	h := newHarness(t,
		&llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}},
	)
	ag := h.m.opts.Agent
	ag.Subscription = func(string) bool { return true }
	ag.Price = &llm.Price{Input: 1, Output: 2}
	h.keys("hi")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	s := h.m.exitSummary()
	if !strings.Contains(s, "subscription · ~$2.00 list") || strings.Contains(s, "est.") {
		t.Fatalf("exit summary on a subscription:\n%s", s)
	}
	ag.Price = nil
	s = h.m.exitSummary()
	if !strings.Contains(s, "session") || !strings.Contains(s, " subscription ·") || strings.Contains(s, "$") {
		t.Fatalf("exit summary on an unpriced subscription:\n%s", s)
	}
}

func TestStatsOnASubscription(t *testing.T) {
	h := subscriptionHarness(t, true)
	h.m.statsCommand()
	v := plain(h.m.View())
	if !strings.Contains(v, "subscription · ~$2.00 list") || strings.Contains(v, "cost $2.00") {
		t.Fatalf("/stats on a subscription:\n%s", v)
	}
}

// /usage and /cost carry the CostNote: it says nothing was billed, and
// that /budget measures the equivalent.
func TestUsageNoteOnASubscription(t *testing.T) {
	h := subscriptionHarness(t, true)
	note := h.m.opts.Agent.CostNote()
	for _, want := range []string{"subscription plan", "nothing is billed per token", "~$2.00", "/budget"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note lacks %q: %s", want, note)
		}
	}
	if strings.Contains(note, "not money spent") {
		t.Fatalf("a subscription note must not use the metered wording: %s", note)
	}
	note = subscriptionHarness(t, false).m.opts.Agent.CostNote()
	if !strings.Contains(note, "subscription plan") || strings.Contains(note, "prices") {
		t.Fatalf("unpriced subscription note sends the user to price it: %s", note)
	}
}

func TestBudgetCommandSaysWhatItCountsOnASubscription(t *testing.T) {
	h := subscriptionHarness(t, true)
	h.keys("/budget 5")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "subscription") || !strings.Contains(v, "list-price equivalent") {
		t.Fatalf("/budget on a subscription:\n%s", v)
	}
	h.keys("/budget")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "list-price equivalent") {
		t.Fatalf("/budget alone on a subscription:\n%s", v)
	}
	// A metered provider's /budget is unchanged.
	h = subscriptionHarness(t, true)
	h.m.opts.Agent.Subscription = nil
	h.keys("/budget 5")
	h.enter()
	if v := plain(h.m.View()); strings.Contains(v, "subscription") {
		t.Fatalf("/budget on a metered provider mentions a subscription:\n%s", v)
	}
}

// A metered model nothing prices gets the exact config entry to add.
func TestUnpricedModelNoteNamesTheConfigKey(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Agent.Model = "glm-5"
	h.m.opts.Agent.Usage = llm.Usage{InputTokens: 10}
	note := h.m.opts.Agent.CostNote()
	want := `"prices": {"glm-5": {"input": <USD per million input tokens>, "output": <USD per million output tokens>}}`
	if !strings.Contains(note, want) {
		t.Fatalf("note lacks the snippet %s: %s", want, note)
	}
}
