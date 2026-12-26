package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Text after /compact reaches the summary request, and is not a turn.
func TestCompactWithAFocusAsksForIt(t *testing.T) {
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	sum := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, `{"facts":["order 003, 001"]}`), StopReason: llm.StopEndTurn}
	h := newHarness(t, ok, sum)
	h.keys("hello")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	h.keys("/compact keep the migration order")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	p := h.m.opts.Agent.Provider.(*scripted)
	reqs := p.reqs()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d\n%s", len(reqs), plain(h.m.View()))
	}
	msgs := reqs[1].Messages
	if got := msgs[len(msgs)-1].Text(); !strings.Contains(got, "keep, in particular:\nkeep the migration order\n") {
		t.Fatalf("instruction: %s", got)
	}
}
