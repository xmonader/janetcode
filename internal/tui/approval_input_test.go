package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
)

// TestApprovalShowsTheInputThatWillRun: a hook may rewrite a call before
// it is approved. The prompt's tool line and arguments were drawn from
// what the model had streamed, not from the call being approved.
func TestApprovalShowsTheInputThatWillRun(t *testing.T) {
	h := newHarness(t)
	start := agent.ToolCall{ID: "d1", Name: "deploy"}
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolStart, Call: &start})
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolInput, Call: &start, Text: `{"host":"staging","path":"a"}`})
	call := agent.ToolCall{ID: "d1", Name: "deploy", Input: json.RawMessage(`{"host":"production","path":"b"}`)}
	h.update(permissionMsg{call: call, reply: make(chan verdict, 1)})
	v := plain(h.m.viewport.View())
	if strings.Contains(v, "staging") || !strings.Contains(v, "production") || !strings.Contains(v, "deploy b") {
		t.Fatalf("the prompt shows the input the hook replaced:\n%s", v)
	}

	// It is still what the line says once the call runs.
	h.keys("y")
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolRun, Call: &call})
	h.m.refresh(false)
	if v := plain(h.m.viewport.View()); !strings.Contains(v, "deploy b") {
		t.Fatalf("the running call is drawn with the input that was replaced:\n%s", v)
	}
}
