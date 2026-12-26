package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

type countingAwake struct{ holds, releases int }

func (c *countingAwake) Acquire() func() {
	c.holds++
	return func() { c.releases++ }
}

func TestTurnHoldsAwakeOnlyWhenEnabled(t *testing.T) {
	ctx := context.Background()

	a := &Agent{Provider: &fake{responses: []*llm.Response{text("done")}}, Tools: tool.NewRegistry(), Model: "m"}
	ca := &countingAwake{}
	a.KeepAwake, a.Awake = true, ca
	if err := a.Run(ctx, "hi", nil); err != nil {
		t.Fatal(err)
	}
	if ca.holds != 1 || ca.releases != 1 {
		t.Fatalf("holds=%d releases=%d, want 1 each", ca.holds, ca.releases)
	}

	// A failed turn releases too.
	b := &Agent{Provider: &fake{errs: []error{errors.New("boom")}}, Tools: tool.NewRegistry(), Model: "m"}
	cb := &countingAwake{}
	b.KeepAwake, b.Awake = true, cb
	_ = b.Run(ctx, "hi", nil)
	if cb.holds != 1 || cb.releases != 1 {
		t.Fatalf("failed turn: holds=%d releases=%d", cb.holds, cb.releases)
	}

	// Subagents and default agents do not touch the keeper.
	c := &Agent{Provider: &fake{responses: []*llm.Response{text("done")}}, Tools: tool.NewRegistry(), Model: "m"}
	cc := &countingAwake{}
	c.Awake = cc // KeepAwake left false, as subagents build it
	if err := c.Run(ctx, "hi", nil); err != nil {
		t.Fatal(err)
	}
	if cc.holds != 0 {
		t.Fatalf("subagent acquired %d holds", cc.holds)
	}
}
