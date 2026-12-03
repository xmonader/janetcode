package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Leaving the alternate screen erased everything the run drew; the
// summary printed after it names what was done, what it cost and the
// command that comes back to it.
func TestExitSummaryNamesCostChangesAndResume(t *testing.T) {
	h := newHarness(t,
		&llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "w1", Name: "write_file", Input: []byte(`{"path":"n.txt","content":"x\n"}`)}}}, StopReason: llm.StopToolUse, Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50}},
		&llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "written"), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 1000, OutputTokens: 50}},
	)
	if s := h.m.exitSummary(); s != "" {
		t.Fatalf("a session with nothing in it printed a summary: %q", s)
	}
	h.m.opts.Agent.AutoApprove = true
	h.m.opts.Agent.Price = &llm.Price{Input: 1, Output: 2}
	h.keys("make n.txt")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	s := h.m.exitSummary()
	for _, want := range []string{"1 turn", "$0.0022 est.", "in 2.0k · out 100", "1 file changed", "1 turn this run", "janetcode --resume " + h.m.opts.Session.Meta.ID} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%q", want, s)
		}
	}
}

// The turn counter runs for the whole process while cost and tokens
// follow the session; after /clear the summary counted the earlier
// session's turns against the new one, and a /clear with nothing after
// it printed nothing, losing the id of the session that held the work.
func TestExitSummaryAfterClear(t *testing.T) {
	ok := func() *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	}
	h := newHarness(t, ok(), ok(), ok())
	turn := func(p string) {
		h.keys(p)
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
	}
	turn("one")
	turn("two")
	first := h.m.opts.Session.Meta.ID
	h.keys("/clear")
	h.enter()
	if h.m.opts.Session.Meta.ID == first {
		t.Fatal("/clear did not start a new session; the test proves nothing")
	}
	s := h.m.exitSummary()
	if !strings.Contains(s, "earlier this run: "+first) {
		t.Fatalf("a /clear with nothing after it lost the earlier session:\n%s", s)
	}
	turn("three")
	s = h.m.exitSummary()
	for _, want := range []string{"1 turn this run", "earlier this run: " + first, "janetcode --resume " + h.m.opts.Session.Meta.ID} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
}
