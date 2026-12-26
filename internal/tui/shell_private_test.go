package tui

import (
	"fmt"
	"os"
	"path/filepath"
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

// What a "!command" prints is shown and shared without its credentials;
// "!!command" shows them, since only the user sees it.
func TestBangOutputHidesCredentials(t *testing.T) {
	h := newHarness(t)
	key := "ghp_" + strings.Repeat("a1B2", 9)
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, "k.txt"), []byte("token "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.typed("!cat k.txt")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	msgs, view := fmt.Sprint(h.m.opts.Agent.MessagesSnapshot()), plain(h.m.View())
	if strings.Contains(msgs, key) || strings.Contains(view, key) {
		t.Fatalf("the key got out:\n%s\n%s", msgs, view)
	}
	if !strings.Contains(msgs, "token ") || !strings.Contains(h.m.status, "1 credential hidden") {
		t.Errorf("status %q, messages %s", h.m.status, msgs)
	}
	h.typed("!!cat k.txt")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if !strings.Contains(plain(h.m.View()), key) {
		t.Error("!! hides the value from the user too")
	}
	if strings.Contains(fmt.Sprint(h.m.opts.Agent.MessagesSnapshot()), key) {
		t.Error("!! shared the key")
	}
}
