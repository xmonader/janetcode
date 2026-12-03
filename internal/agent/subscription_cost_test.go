package agent

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// A session that used both a coding plan and a metered model has real
// spend in its total: it is not "subscription", and the note says how
// much of it is a list-price equivalent.
func TestMixedSubscriptionAndMeteredSession(t *testing.T) {
	a := &Agent{}
	a.Prices = func(string) *llm.Price { return &llm.Price{Input: 1, Output: 2} }
	a.Subscription = func(m string) bool { return m == "plan-model" }
	a.addUsage("plan-model", llm.Usage{InputTokens: 1_000_000})
	if !a.SubscriptionOnly() {
		t.Fatal("a session on a plan only is not subscription-only")
	}
	a.addUsage("paid-model", llm.Usage{InputTokens: 1_000_000})
	if a.SubscriptionOnly() || !a.UsesSubscription() {
		t.Fatal("a mixed session was classified as one or the other")
	}
	if label, _ := a.CostLabel(); label != "$2.00 est." {
		t.Fatalf("mixed label = %q", label)
	}
	note := a.CostNote()
	if !strings.Contains(note, "$1.00 of it is a list-price equivalent on a subscription plan") {
		t.Fatalf("mixed note = %s", note)
	}
	out := FormatUsageByModel(a.UsageByModel(), a.PriceOf, a.Subscription)
	if !strings.Contains(out, "subscription · ~$1.00 list") || !strings.Contains(out, "$1.00 est.") {
		t.Fatalf("per-model rows:\n%s", out)
	}
	// An unpriced model on a plan reads as the plan, not as unpriced.
	b := &Agent{}
	b.Subscription = func(string) bool { return true }
	b.addUsage("glm-5", llm.Usage{InputTokens: 10})
	if label, ok := b.CostLabel(); !ok || label != "subscription" {
		t.Fatalf("unpriced plan label = %q %v", label, ok)
	}
	if out := FormatUsageByModel(b.UsageByModel(), b.PriceOf, b.Subscription); !strings.HasSuffix(out, " · subscription") {
		t.Fatalf("unpriced plan row:\n%s", out)
	}
}

// A metered model nothing prices is told exactly which config key fixes it.
func TestUnpricedNoteNamesTheModelAndKey(t *testing.T) {
	a := &Agent{}
	a.addUsage("qwen3.7-flash", llm.Usage{InputTokens: 10})
	note := a.CostNote()
	if !strings.Contains(note, `"prices": {"qwen3.7-flash": {"input": <USD per million input tokens>`) {
		t.Fatalf("note = %s", note)
	}
}
