package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
)

func TestLiveOutputUnderTheRunningTool(t *testing.T) {
	h := newHarness(t)
	call := agent.ToolCall{ID: "c1", Name: "bash", Input: []byte(`{"command":"make"}`)}
	h.m.applyEvent(agent.Event{Kind: agent.EvToolRun, Call: &call})
	update := func(text string) string {
		h.m.applyEvent(agent.Event{Kind: agent.EvToolOutput, Call: &call, Text: text})
		h.m.refresh(false)
		return plain(h.m.View())
	}
	height := func() int { return strings.Count(h.m.lastContent, "\n") }
	update("compile-a\ncompile-b\ncompile-c")
	tall := height()
	v := update("link-d")
	if !strings.Contains(v, "link-d") || strings.Contains(v, "compile-a") {
		t.Fatalf("latest lines not shown:\n%s", v)
	}
	if height() != tall {
		t.Fatalf("the block shrank: %d then %d lines", tall, height())
	}
	h.m.applyEvent(agent.Event{Kind: agent.EvToolResult, Call: &call, Output: "built"})
	h.m.refresh(false)
	if v := plain(h.m.View()); strings.Contains(v, "link-d") || !strings.Contains(v, "built") {
		t.Fatalf("result did not replace the live lines:\n%s", v)
	}
	// A late update does not come back under a finished call.
	if v := update("stale-line"); strings.Contains(v, "stale-line") {
		t.Fatalf("finished call shows live output:\n%s", v)
	}
}

func TestLiveOutputFewerRowsWhenShort(t *testing.T) {
	e := &entry{}
	e.setLive("1\n2\n3\n4\n5")
	for limit, want := range map[int]int{4: 2, 5: 3, 40: 5} {
		rows := liveBlock(e, 80, renderOpts{cap: limit})
		if len(rows) != want || !strings.Contains(rows[want-1], "5") {
			t.Errorf("cap %d: rows %q, want the last %d", limit, rows, want)
		}
	}
}

func TestQueueKeepsOnlyTheNewestLiveOutput(t *testing.T) {
	q := &eventQueue{scheduled: true}
	a, b := &agent.ToolCall{ID: "a"}, &agent.ToolCall{ID: "b"}
	q.push(agent.Event{Kind: agent.EvToolRun, Call: a})
	for i := range 3 * queueMaxEvents {
		q.push(agent.Event{Kind: agent.EvToolOutput, Call: a, Text: fmt.Sprint(i)})
	}
	q.push(agent.Event{Kind: agent.EvToolOutput, Call: b, Text: "other"})
	q.push(agent.Event{Kind: agent.EvToolResult, Call: a})
	got := q.drain()
	if len(got) != 4 || got[1].Text != fmt.Sprint(3*queueMaxEvents-1) || got[2].Text != "other" || got[3].Kind != agent.EvToolResult {
		t.Fatalf("queued %+v", got)
	}
}

// The user's own !command shows its output while it runs.
func TestBangCommandShowsLiveOutput(t *testing.T) {
	h := newHarness(t)
	h.keys(`!echo bang-early; sleep 2; echo bang-late`)
	h.enter()
	seen := false
	h.pump(func() bool {
		seen = seen || h.m.turn.running && strings.Contains(plain(h.m.View()), "  bang-early")
		return !h.m.turn.running
	})
	if !seen {
		t.Fatal("nothing was shown while the command ran")
	}
}
