package agent

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/cron"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

func promptTexts(ps []RewindPrompt) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Text)
	}
	return out
}

// Only what opened a turn is offered: not shell output shared between
// turns, not the harness's own rounds, and a prompt that followed such
// output is shown without it. N is what RewindBeforeUser takes.
func TestRewindPromptsListsWhatTheUserSent(t *testing.T) {
	a, _ := newAgent(t, &fake{responses: []*llm.Response{text("1"), text("2"), text("3"), text("4")}}, nil)
	a.Log = &session.Memory{}
	run := func(s string) {
		t.Helper()
		if err := a.Run(context.Background(), s, nil); err != nil {
			t.Fatal(err)
		}
	}
	run("first")
	a.AddContext("I ran this command myself: ls")
	run("second @nothing\n\n<attached path=\"nothing\">\nbody\n</attached>")
	run("tick" + cron.Rules)
	run(goalPrompt(Goal{Objective: "ship it", MaxRounds: 3}))
	a.AddContext("output shared and not yet followed by a prompt")

	got, compacted := a.RewindPrompts()
	if compacted || len(got) != 2 || got[0].Text != "first" || got[1].Text != "second @nothing" {
		t.Fatalf("prompts = %q (compacted %v)", promptTexts(got), compacted)
	}
	if got[0].N != 1 || got[1].N != 2 || got[0].Turn != 1 || got[1].Turn != 2 {
		t.Fatalf("prompts = %+v", got)
	}
	if _, err := a.RewindBeforeUser(got[1].N); err != nil {
		t.Fatal(err)
	}
	if left, _ := a.RewindPrompts(); len(left) != 1 || left[0].Text != "first" {
		t.Fatalf("after the cut: %q", promptTexts(left))
	}
}

// A compaction folds the oldest prompts into a summary: they are gone from
// the conversation, so they are not offered, and the list says why.
func TestRewindPromptsAfterACompaction(t *testing.T) {
	a, _ := newAgent(t, &fake{responses: []*llm.Response{text("1"), text("2"), text("3"), text("the summary"), text("4")}}, nil)
	a.Log = &session.Memory{}
	for _, s := range []string{"first", "second", "third"} {
		if err := a.Run(context.Background(), s, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Compact(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got, compacted := a.RewindPrompts(); !compacted || len(got) != 0 {
		t.Fatalf("prompts = %q (compacted %v)", promptTexts(got), compacted)
	}
	if err := a.Run(context.Background(), "fourth", nil); err != nil {
		t.Fatal(err)
	}
	got, _ := a.RewindPrompts()
	if len(got) != 1 || got[0].Text != "fourth" || got[0].Turn != 4 {
		t.Fatalf("prompts = %+v", got)
	}
	if _, err := a.RewindBeforeUser(got[0].N); err != nil {
		t.Fatalf("a listed prompt cannot be rewound to: %v", err)
	}
}

// A turn that changed nothing has no checkpoint of its own; the next one
// that did covers it.
func TestRewindFilesTurn(t *testing.T) {
	a, _ := threeTurns(t)
	if got := a.RewindFilesTurn(2); got != 2 {
		t.Fatalf("turn 2 = %d", got)
	}
	if got := a.RewindFilesTurn(4); got != 0 {
		t.Fatalf("past the last checkpoint = %d", got)
	}
	if got := a.RewindFilesTurn(0); got != 0 {
		t.Fatalf("unknown turn = %d", got)
	}
	a.cp.all = a.cp.all[1:]
	if got := a.RewindFilesTurn(1); got != 2 {
		t.Fatalf("turn without a checkpoint = %d", got)
	}
}
