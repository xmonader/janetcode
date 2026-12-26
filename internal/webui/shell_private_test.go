package webui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/present"
)

func TestWebDoubleBangIsNotShared(t *testing.T) {
	s, _, _, _ := cdServer(t)
	run := func(line string) {
		t.Helper()
		if err := s.submit(line); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			s.mu.Lock()
			running := s.running
			s.mu.Unlock()
			if !running {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the command did not finish")
			}
		}
	}
	run("!!echo only-for-me")
	if msgs := fmt.Sprint(s.opts.Agent.MessagesSnapshot()); strings.Contains(msgs, "only-for-me") {
		t.Fatalf("the private command reached the conversation: %s", msgs)
	}
	said := false
	s.mu.Lock()
	for _, e := range s.entries {
		said = said || strings.Contains(e.Summary, present.NotShared)
		if present.PrivateShell(e.CallID) && guestEntry(e) != nil {
			t.Error("a guest would see the private command")
		}
	}
	s.mu.Unlock()
	if !said {
		t.Error("the card does not say it was not shared")
	}
	run("!echo for-both")
	if msgs := fmt.Sprint(s.opts.Agent.MessagesSnapshot()); !strings.Contains(msgs, "for-both") {
		t.Fatalf("a plain ! command was not shared: %s", msgs)
	}
}
