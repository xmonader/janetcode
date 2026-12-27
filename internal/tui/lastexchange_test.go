package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Everything on the alternate screen goes when the interface does, the answer
// someone quit to act on with it.
func TestTheLastExchangeIsLeftOnTheShell(t *testing.T) {
	say := func(s string) *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, s), StopReason: llm.StopEndTurn}
	}
	h := newHarness(t, say("the first answer"), say("run `make install` as root"))
	if s := h.m.lastExchange(); s != "" {
		t.Fatalf("nothing was said, and %q was printed", s)
	}
	for _, p := range []string{"first question", "how do I install it?"} {
		h.keys(p)
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
	}
	h.keys("/help")
	h.enter()
	s := plain(h.m.lastExchange())
	q, a := strings.Index(s, "how do I install it?"), strings.Index(s, "make install")
	if q < 0 || a < q {
		t.Fatalf("the last exchange is not there:\n%s", s)
	}
	for _, not := range []string{"first question", "the first answer", "/help"} {
		if strings.Contains(s, not) {
			t.Errorf("%q is printed too:\n%s", not, s)
		}
	}
}
