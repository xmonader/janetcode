package agent

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// A reply that was only reasoning (one cut off at the output limit while
// still planning) must not lose every block when old reasoning is
// dropped: an empty message fails validation, and with it every later
// request of the session. A gram session was wedged on
// "llm: empty message at index 5" for every turn after a prune.
func TestStripOldThinkingNeverEmptiesAMessage(t *testing.T) {
	a := &Agent{Model: "m"}
	a.Messages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "build gram"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockThinking, Text: "a long plan", Via: "reasoning"}}},
		llm.TextMessage(llm.RoleUser, "[harness] your reply was cut off"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockThinking, Text: "short"}, {Type: llm.BlockText, Text: "done"}}},
		llm.TextMessage(llm.RoleUser, "continue"),
		llm.TextMessage(llm.RoleAssistant, "ok"),
	}
	if n := a.stripOldThinking(); n != 2 {
		t.Fatalf("dropped %d thinking blocks, want 2", n)
	}
	if err := (llm.Request{Model: "m", Messages: a.Messages}).Validate(); err != nil {
		t.Fatalf("history after the strip does not validate: %v", err)
	}
	if got := a.Messages[1].Blocks; len(got) != 1 || got[0].Type != llm.BlockText || got[0].Text != reasoningOmitted {
		t.Fatalf("reasoning-only reply became %+v", got)
	}
	if got := a.Messages[3].Blocks; len(got) != 1 || got[0].Text != "done" {
		t.Fatalf("a reply with text kept %+v", got)
	}
}

// A history that already holds an empty reply (logged by a build before
// the fix, and restored on resume) is healed before the next request,
// in memory and in the log the next resume reads.
func TestAnEmptyReplyInAStoredHistoryIsHealedBeforeTheCall(t *testing.T) {
	f := &fake{responses: []*llm.Response{text("hi")}}
	a, _ := newAgent(t, f, nil)
	a.Log = &session.Memory{}
	a.Messages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "build gram"),
		{Role: llm.RoleAssistant},
		llm.TextMessage(llm.RoleUser, "[harness] your reply was cut off"),
		llm.TextMessage(llm.RoleAssistant, "ok"),
	}
	if err := a.Run(context.Background(), "continue", func(Event) {}); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	if len(f.requests) != 1 {
		t.Fatalf("%d requests, want 1", len(f.requests))
	}
	if err := f.requests[0].Validate(); err != nil {
		t.Fatalf("request sent: %v", err)
	}
	if got := a.Messages[1].Blocks; len(got) != 1 || got[0].Text != reasoningOmitted {
		t.Fatalf("history not healed: %+v", got)
	}
}
