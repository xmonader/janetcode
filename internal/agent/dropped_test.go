package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestCancelledPromptIsMarkedDropped(t *testing.T) {
	f := &fake{errs: []error{context.Canceled}, responses: []*llm.Response{nil, text("ok"), text("ok")}}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
	if err := a.Run(context.Background(), "create /yolo", func(Event) {}); err == nil {
		t.Fatal("the first turn was not cancelled")
	}
	for _, prompt := range []string{"write a tutorial", "now the next one"} {
		if err := a.Run(context.Background(), prompt, func(Event) {}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, b := range f.requests[1].Messages[0].Blocks {
		got = append(got, b.Text)
	}
	if len(got) != 3 || got[0] != "create /yolo" || got[1] != droppedPromptNote || got[2] != "write a tutorial" {
		t.Fatalf("second request's prompt = %q", got)
	}
	last := f.requests[2].Messages
	if s := last[len(last)-1].Text(); strings.Contains(s, "cancelled") || !strings.Contains(s, "now the next one") {
		t.Fatalf("an answered turn left the note behind: %q", s)
	}
}

// The note closes off the cancelled prompt, not what was added after it,
// and does not follow the agent into another session.
func TestDroppedNoteStaysWithItsPrompt(t *testing.T) {
	cancelled := func() *Agent {
		f := &fake{errs: []error{context.Canceled}}
		a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
		_ = a.Run(context.Background(), "create /yolo", func(Event) {})
		return a
	}
	a := cancelled()
	a.AddContext("I ran go test: FAIL")
	a.AddContext("more")
	var got []string
	for _, b := range a.Messages[0].Blocks {
		got = append(got, b.Text)
	}
	if want := []string{"create /yolo", droppedPromptNote, "I ran go test: FAIL", "more"}; !slices.Equal(got, want) {
		t.Errorf("blocks = %q, want %q", got, want)
	}

	a = cancelled()
	sess, err := session.New(t.TempDir(), t.TempDir(), "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.OpenSession(sess, []llm.Message{llm.TextMessage(llm.RoleUser, "another session's prompt")}); err != nil {
		t.Fatal(err)
	}
	a.AddContext("context")
	if s := a.Messages[len(a.Messages)-1].Text(); strings.Contains(s, "cancelled") {
		t.Errorf("the note crossed into another session: %q", s)
	}

	a = cancelled()
	a.Messages = []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: "[harness] go on", Synthetic: true}}}}
	if n := a.unansweredPrompt(); n != 0 {
		t.Errorf("a harness note counted as a prompt (%d)", n)
	}
}
