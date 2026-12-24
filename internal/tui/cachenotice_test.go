package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// A model switch in a long session says what the next message will cost,
// once, on the key that made it.
func TestModelSwitchSaysTheCacheCost(t *testing.T) {
	r := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 10_000, CacheReadTokens: 70_000}}
	h := newHarness(t, r)
	h.keys("hello")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	h.keys("/model other")
	h.enter()
	h.keys("x")
	view := plain(h.m.View())
	if n := strings.Count(view, "re-sends about"); n != 1 {
		t.Fatalf("notice shown %d times:\n%s", n, view)
	}
}
