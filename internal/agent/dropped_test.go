package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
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
