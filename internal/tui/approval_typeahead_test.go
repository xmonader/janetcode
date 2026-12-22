package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

// TestTypeAheadDoesNotAnswerAnApproval: a prompt that came up in the middle
// of a sentence took its next letters for answers, so the "a" of "and"
// allowed the tool for the whole session. Keys that carry on the typing go
// on with the message; the prompt answers after a pause.
func TestTypeAheadDoesNotAnswerAnApproval(t *testing.T) {
	h := newHarness(t)
	h.m.startTurn("thinking")
	h.keys("check the tests ")
	reply := putUp(h, bashCall("rm -rf build"))
	h.keys("an")
	h.update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	h.keys("yx")
	h.update(tea.KeyMsg{Type: tea.KeyBackspace})
	h.enter()
	select {
	case v := <-reply:
		t.Fatalf("typing answered the prompt with %v", v.d)
	default:
	}
	if h.m.pending == nil || h.m.denying {
		t.Fatal("typing took the prompt out of its question")
	}
	if v := plain(h.m.View()); !strings.Contains(v, "pause") {
		t.Errorf("nothing says why the keys did not answer:\n%s", v)
	}

	// After a pause the keys are the prompt's.
	h.m.pending.typedAt = time.Now().Add(-time.Second)
	h.keys("y")
	select {
	case v := <-reply:
		if v.d != agent.Allow {
			t.Fatalf("answered %v, want allow", v.d)
		}
	default:
		t.Fatal("y after a pause did not answer")
	}
	if got := h.m.input.Value(); got != "check the tests an y" {
		t.Fatalf("composer = %q, want what was typed over the prompt kept", got)
	}
}

// TestTypingDoesNotHoldBackEscOrCtrlC: the keys that refuse work at once.
func TestTypingDoesNotHoldBackEscOrCtrlC(t *testing.T) {
	for _, k := range []tea.KeyType{tea.KeyEsc, tea.KeyCtrlC} {
		h := newHarness(t)
		h.m.startTurn("thinking")
		h.keys("half")
		reply := putUp(h, bashCall("ls"))
		h.update(tea.KeyMsg{Type: k})
		select {
		case v := <-reply:
			if v.d != agent.Deny {
				t.Errorf("%v answered %v, want deny", k, v.d)
			}
		default:
			t.Errorf("%v did not answer", k)
		}
	}
}

// TestClickAnswersAnApprovalThatInterruptedTyping: a click is aimed at the
// prompt, so it is not taken for a letter of the message.
func TestClickAnswersAnApprovalThatInterruptedTyping(t *testing.T) {
	h := newHarness(t)
	h.m.startTurn("thinking")
	h.keys("half")
	reply := putUp(h, bashCall("ls"))
	h.m.pending.shownAt = time.Now().Add(-clickGuard)
	h.m.clickPermission("y")
	select {
	case v := <-reply:
		if v.d != agent.Allow {
			t.Fatalf("answered %v, want allow", v.d)
		}
	default:
		t.Fatal("the click did not answer")
	}
	if got := h.m.input.Value(); got != "half" {
		t.Fatalf("composer = %q, want the draft as it was", got)
	}
}
