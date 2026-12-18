package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func runTwoTurns(t *testing.T, turn, batch []string, model string) *fake {
	t.Helper()
	f := &fake{responses: []*llm.Response{text("one"), text("two")}}
	a, _ := newAgent(t, f, nil)
	a.Model = model
	a.TurnNoteModels, a.BatchNoteModels = turn, batch
	_, emit := collect()
	for _, q := range []string{"first", "second"} {
		if err := a.Run(context.Background(), q, emit); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestModelNotesOffByDefault(t *testing.T) {
	f := runTwoTurns(t, nil, nil, "deepseek-v4-flash")
	for _, r := range f.requests {
		if r.System != "sys" {
			t.Fatalf("system changed: %q", r.System)
		}
		for _, m := range r.Messages {
			if strings.Contains(m.Text(), "ends this turn") {
				t.Fatalf("note present with empty config: %q", m.Text())
			}
		}
	}
	if got := f.requests[0].Messages[0].Text(); got != "first" {
		t.Fatalf("user text = %q", got)
	}
}

func TestModelNotesMatchingModel(t *testing.T) {
	g := []string{"deepseek-v4*-flash"}
	f := runTwoTurns(t, g, g, "openrouter/deepseek-v4-pro-flash")
	if len(f.requests) != 2 {
		t.Fatalf("requests = %d", len(f.requests))
	}
	r0, r1 := f.requests[0], f.requests[1]
	if !strings.HasPrefix(r0.System, "sys") || !strings.Contains(r0.System, "single response") {
		t.Fatalf("batch line missing: %q", r0.System)
	}
	if r0.System != r1.System {
		t.Fatal("system prefix differs across turns")
	}
	if !strings.Contains(r0.Messages[0].Text(), "ends this turn") {
		t.Fatalf("turn note missing: %q", r0.Messages[0].Text())
	}
	// The second request keeps the first user message byte for byte and
	// notes only the new one.
	if r1.Messages[0].Text() != r0.Messages[0].Text() {
		t.Fatal("earlier user message mutated")
	}
	if !strings.Contains(r1.Messages[2].Text(), "ends this turn") {
		t.Fatalf("second turn note missing: %q", r1.Messages[2].Text())
	}
}

func TestModelNotesNonMatchingModel(t *testing.T) {
	f := runTwoTurns(t, []string{"deepseek-*"}, []string{"deepseek-*"}, "kimi-k2")
	if f.requests[0].System != "sys" || f.requests[0].Messages[0].Text() != "first" {
		t.Fatal("non-matching model was changed")
	}
}
