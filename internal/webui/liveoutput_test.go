package webui

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
)

// Live output reaches the pages that are open and is kept nowhere: not in
// the thread, not in the replay log, and a guest is not sent it.
func TestLiveOutputIsSentAndNotKept(t *testing.T) {
	s := newServer(context.Background(), Options{Version: "test"})
	ch := make(chan envelope, 64)
	s.subs[ch] = struct{}{}
	call := &agent.ToolCall{ID: "c1", Name: "bash", Input: []byte(`{"command":"make"}`)}
	s.apply(agent.Event{Kind: agent.EvToolRun, Call: call})
	for len(ch) > 0 {
		<-ch
	}
	logged, seq := len(s.log), s.seq

	s.apply(agent.Event{Kind: agent.EvToolOutput, Call: call, Text: "building"})
	if len(ch) != 1 {
		t.Fatalf("%d messages", len(ch))
	}
	msg := <-ch
	if msg.Type != "tool_output" || msg.Live == nil || msg.Live.Text != "building" || msg.Live.ID != s.entries[len(s.entries)-1].ID {
		t.Fatalf("sent %+v", msg)
	}
	if len(s.log) != logged || s.seq != seq || s.entries[len(s.entries)-1].Output != "" {
		t.Fatal("live output was kept")
	}
	if _, ok := guestView(msg); ok {
		t.Fatal("a guest would see live output")
	}

	// A page that is behind misses updates; it is not dropped for them.
	for range 200 {
		s.apply(agent.Event{Kind: agent.EvToolOutput, Call: call, Text: "more"})
	}
	if _, open := s.subs[ch]; !open || len(ch) > cap(ch)/2 {
		t.Fatalf("subscriber open=%v queued=%d", open, len(ch))
	}

	s.apply(agent.Event{Kind: agent.EvToolResult, Call: call, Output: "ok"})
	for len(ch) > 0 {
		<-ch
	}
	s.apply(agent.Event{Kind: agent.EvToolOutput, Call: call, Text: "late"})
	if len(ch) != 0 {
		t.Fatal("output sent for a finished call")
	}
}
