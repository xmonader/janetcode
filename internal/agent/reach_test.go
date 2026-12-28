package agent

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
)

// A front-end words its choices by what an answer reaches, so a call says
// when a yes covers no more than itself, and a subagent's offers no ladder:
// the rung chosen there never comes back.
func TestPromptSaysWhatAnAnswerReaches(t *testing.T) {
	var asked []ToolCall
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"x","content":"1"}`),
		toolCall("t2", "write_file", `{"path":"guarded","content":"2"}`),
		text("done"),
	}}
	a, _ := newAgent(t, f, ApproverFunc(func(_ context.Context, c ToolCall) (Decision, error) {
		asked = append(asked, c)
		return Deny, nil
	}))
	rule, err := perm.Parse("write_file(guarded)")
	if err != nil {
		t.Fatal(err)
	}
	a.AddRule(perm.Ask, rule)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 {
		t.Fatalf("asked %d times", len(asked))
	}
	if c := asked[0]; c.OnceOnly || c.Brief == "" {
		t.Errorf("a plain write: %+v", c)
	}
	if c := asked[1]; !c.OnceOnly || c.Brief != "" {
		t.Errorf("a call an ask rule holds: once=%v brief=%q", c.OnceOnly, c.Brief)
	}

	var got ToolCall
	b := bubbled{name: "helper", to: ApproverFunc(func(_ context.Context, c ToolCall) (Decision, error) {
		got = c
		return Deny, nil
	})}
	if _, err := b.Approve(context.Background(), ToolCall{Rule: "bash(go test *)", Rungs: []RuleRung{{Rule: "bash(go test ./x)"}, {Rule: "bash(go test *)"}}}); err != nil {
		t.Fatal(err)
	}
	if !got.Subagent || got.Rungs != nil || got.Rule != "bash(go test *)" {
		t.Errorf("a subagent's call: %+v", got)
	}
}
