package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The second call would pass the cap: it is answered unrun, the turn ends
// with ErrToolLimit, and the history stays sendable.
func TestToolLimitStopsBeforeTheCallThatPassesIt(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("r1", "read_file", `{"path":"a.txt"}`),
		toolCall("r2", "read_file", `{"path":"a.txt"}`),
		text("never reached"),
	}}
	a, _ := newAgent(t, f, nil)
	a.MaxToolCalls = 1
	err := a.Run(context.Background(), "read twice", nil)
	if !errors.Is(err, ErrToolLimit) {
		t.Fatalf("err = %v", err)
	}
	if calls, _ := a.Stats().ToolCalls(); calls != 1 || len(f.requests) != 3 { // the third is the closing reply
		t.Fatalf("tool calls = %d, model calls = %d", calls, len(f.requests))
	}
	last := beforeClosing(a.Messages)
	if last.Role != llm.RoleUser || len(last.Blocks) == 0 || last.Blocks[0].ToolUseID != "r2" {
		t.Fatalf("last message = %+v", last)
	}
}

// A productive turn is extended past the built-in 100-call window, but the
// user's MaxToolCalls still ends it at its own number.
func TestToolLimitBeatsProgressAwareExtension(t *testing.T) {
	run := func(limit int) (*Agent, error) {
		var rs []*llm.Response
		for i := 0; i < 150; i++ {
			rs = append(rs, toolCall(fmt.Sprintf("w%d", i), "write_file", fmt.Sprintf(`{"path":"f%d.txt","content":"x"}`, i)))
		}
		rs = append(rs, text("done"))
		a, _ := newAgent(t, &fake{responses: rs}, nil)
		a.MaxToolCalls = limit
		a.AutoApprove = true
		return a, a.Run(context.Background(), "write many", nil)
	}
	if a, err := run(0); err != nil {
		t.Fatalf("unlimited productive turn: %v", err)
	} else if calls, _ := a.Stats().ToolCalls(); calls != 150 {
		t.Fatalf("calls = %d", calls)
	}
	a, err := run(120)
	if !errors.Is(err, ErrToolLimit) {
		t.Fatalf("err = %v", err)
	}
	if calls, _ := a.Stats().ToolCalls(); calls != 120 {
		t.Fatalf("calls = %d, want 120", calls)
	}
}
