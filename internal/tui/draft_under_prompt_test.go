package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

// TestDraftReturnedUnderAPromptSurvives: a question, a secret or the
// external editor that finished while an approval prompt was up put its text
// back in the composer under the prompt. The prompt hid it, and denying
// cleared the composer for the reason, so the message was lost.
func TestDraftReturnedUnderAPromptSurvives(t *testing.T) {
	const draft = "half a message"
	for name, finish := range map[string]func(t *testing.T, h *harness){
		"question": func(t *testing.T, h *harness) {
			h.keys(draft)
			h.update(askMsg{ctx: context.Background(), reply: make(chan []agent.Answer, 1),
				questions: []agent.Question{{Prompt: "which?", Options: []agent.AskOption{{Label: "A"}, {Label: "B"}}}}})
			putUp(h, bashCall("ls"))
			h.m.finishAsk()
		},
		"secret": func(t *testing.T, h *harness) {
			h.keys(draft)
			h.update(secretMsg{reply: make(chan agent.SecretReply, 1)})
			putUp(h, bashCall("ls"))
			h.m.finishSecret("", true)
		},
		"editor": func(t *testing.T, h *harness) {
			putUp(h, bashCall("ls"))
			path := filepath.Join(t.TempDir(), "prompt.md")
			if err := os.WriteFile(path, []byte(draft+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			h.update(editorDoneMsg{path: path})
		},
		"dictation": func(t *testing.T, h *harness) {
			putUp(h, bashCall("ls"))
			h.update(voiceDoneMsg{text: draft})
		},
		"dictation after a draft": func(t *testing.T, h *harness) {
			h.keys("half a")
			h.m.lastTyped = time.Time{}
			putUp(h, bashCall("ls"))
			h.update(voiceDoneMsg{text: "message"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.m.startTurn("thinking")
			finish(t, h)
			if got := h.m.input.Value(); got != "" {
				t.Errorf("the prompt's composer holds %q", got)
			}
			if h.m.pending == nil {
				t.Fatal("the prompt went away")
			}
			h.keys("n")
			h.keys("no")
			h.update(tea.KeyMsg{Type: tea.KeyEnter})
			if h.m.pending != nil {
				t.Fatal("the prompt is still up")
			}
			if got := h.m.input.Value(); got != draft {
				t.Errorf("composer = %q after the prompt, want %q", got, draft)
			}
		})
	}
}

// TestDraftSurvivesAPromptClosingUnderAQuestion is the other order: the
// prompt held the draft, and closed (its call was withdrawn) while a
// question had the composer.
func TestDraftSurvivesAPromptClosingUnderAQuestion(t *testing.T) {
	h := newHarness(t)
	h.m.startTurn("thinking")
	h.keys("half a message")
	putUp(h, bashCall("ls"))
	h.update(askMsg{ctx: context.Background(), reply: make(chan []agent.Answer, 1),
		questions: []agent.Question{{Prompt: "which?", Options: []agent.AskOption{{Label: "A"}, {Label: "B"}}}}})
	h.m.closePending()
	h.m.finishAsk()
	if got := h.m.input.Value(); got != "half a message" {
		t.Fatalf("composer = %q, want the draft back", got)
	}
}
