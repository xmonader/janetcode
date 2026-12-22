package tui

import (
	"context"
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

// The keys a prompt passes on edit the message as the composer would: at
// the cursor, and a paste chip goes as one.
func TestTypeAheadEditsTheMessageAtItsCursor(t *testing.T) {
	answer := func(h *harness, reply chan verdict) {
		h.m.pending.typedAt = time.Now().Add(-time.Second)
		h.keys("y")
		<-reply
	}
	t.Run("cursor", func(t *testing.T) {
		h := newHarness(t)
		h.m.startTurn("x")
		h.keys("delete the file")
		for range len("the file") {
			h.update(tea.KeyMsg{Type: tea.KeyLeft})
		}
		h.keys("n")
		reply := putUp(h, bashCall("ls"))
		h.keys("ot")
		h.update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		answer(h, reply)
		h.keys("!")
		if got := h.m.input.Value(); got != "delete not !the file" {
			t.Errorf("composer = %q", got)
		}
	})
	t.Run("paste chip", func(t *testing.T) {
		h := newHarness(t)
		h.m.startTurn("x")
		h.keys("a")
		h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(strings.Repeat("line\n", 20)), Paste: true})
		h.keys("x")
		chip := strings.TrimSuffix(h.m.input.Value(), "x")
		reply := putUp(h, bashCall("ls"))
		h.update(tea.KeyMsg{Type: tea.KeyBackspace})
		if got := h.m.pending.draft; got != chip {
			t.Fatalf("draft = %q, want %q", got, chip)
		}
		h.update(tea.KeyMsg{Type: tea.KeyBackspace})
		answer(h, reply)
		if got := h.m.input.Value(); got != "a" {
			t.Errorf("composer = %q, want the chip gone whole", got)
		}
	})
}

// A prompt that is withdrawn under the typing hands the pause on to the one
// queued behind it.
func TestTypeAheadDoesNotAnswerTheNextPrompt(t *testing.T) {
	h := newHarness(t)
	h.m.startTurn("x")
	h.keys("check the ")
	first, second := bashCall("ls"), bashCall("rm -rf build")
	first.ID, second.ID = "q1", "q2"
	ctx, cancel := context.WithCancel(context.Background())
	r1, r2 := make(chan verdict, 1), make(chan verdict, 1)
	h.update(permissionMsg{ctx: ctx, call: first, reply: r1})
	h.update(permissionMsg{ctx: context.Background(), call: second, reply: r2})
	h.m.lastTyped = time.Now().Add(-time.Second) // the last key before the prompt
	h.keys("t")
	cancel()
	h.update(agentDoneMsg{})
	if h.m.pending == nil || h.m.pending.call.ID != "q2" {
		t.Fatal("the second prompt is not up")
	}
	h.keys("a")
	select {
	case v := <-r2:
		t.Fatalf("the next letter answered the second prompt with %v", v.d)
	default:
	}
}
