package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/present"
)

// "!!command" is for the user's eyes: it runs and shows, and nothing of
// it joins the conversation. "!command" still does.
func TestDoubleBangIsNotShared(t *testing.T) {
	h := newHarness(t)
	h.typed("!!echo only-for-me")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if msgs := fmt.Sprint(h.m.opts.Agent.MessagesSnapshot()); strings.Contains(msgs, "only-for-me") {
		t.Fatalf("the private command reached the conversation: %s", msgs)
	}
	view := plain(h.m.View())
	for _, want := range []string{"only-for-me", present.NotShared} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	h.typed("!echo for-both")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if msgs := fmt.Sprint(h.m.opts.Agent.MessagesSnapshot()); !strings.Contains(msgs, "for-both") {
		t.Fatalf("a plain ! command was not shared: %s", msgs)
	}
}
