package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
)

// A turn ended because the model's reasoning looped says so, not that
// it repeated a tool call it never made.
func TestReasoningLoopStopSaysWhy(t *testing.T) {
	h := newHarness(t)
	h.m.finishTurn(agentDoneMsg{err: agent.ErrReasoningLoop})
	got := transcriptText(h.m)
	if !strings.Contains(got, "reasoning kept repeating itself") || strings.Contains(got, "same tool call") {
		t.Fatalf("transcript = %q, want the reasoning-loop stop", got)
	}
	if h.m.status != "stuck" {
		t.Fatalf("status = %q, want stuck", h.m.status)
	}
}
