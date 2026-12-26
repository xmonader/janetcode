package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
)

// gated holds its first call until the test releases it, then asks for a
// tool call, so the turn has a second model call to be paused before.
type gated struct {
	started, release chan struct{}
	calls            int
}

func (g *gated) Name() string { return "gated" }
func (g *gated) Stream(ctx context.Context, _ llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	g.calls++
	if g.calls > 1 {
		emit(llm.Event{Type: llm.EventTextDelta, Text: "all done"})
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "all done"), StopReason: llm.StopEndTurn}, nil
	}
	close(g.started)
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "t1", Name: "nothing", Input: []byte(`{}`)}}},
		StopReason: llm.StopToolUse,
	}, nil
}

func pausedHarness(t *testing.T) (*harness, *gated) {
	t.Helper()
	g := &gated{started: make(chan struct{}), release: make(chan struct{})}
	opts := fakeOptions(t)
	opts.Agent.Provider = g
	h := newHarnessFor(t, opts)
	h.keys("go")
	h.enter()
	<-g.started
	h.keys("/pause")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "pausing after this step") {
		t.Fatalf("no pending state:\n%s", v)
	}
	close(g.release)
	h.pump(func() bool { return opts.Agent.PauseState() == agent.Paused })
	return h, g
}

func TestPauseShowsOnTheStatusLineAndResumes(t *testing.T) {
	h, g := pausedHarness(t)
	v := plain(h.m.View())
	if !strings.Contains(v, "paused · /pause resumes") || !strings.Contains(v, "esc to cancel") {
		t.Fatalf("paused view:\n%s", v)
	}
	before := h.m.elapsed()
	time.Sleep(30 * time.Millisecond)
	if d := h.m.elapsed() - before; d > 10*time.Millisecond {
		t.Fatalf("elapsed grew %v while paused", d)
	}
	h.keys("/pause")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if v := plain(h.m.View()); g.calls != 2 || !strings.Contains(v, "all done") || strings.Contains(v, "paused ·") {
		t.Fatalf("calls %d:\n%s", g.calls, v)
	}
}

func TestEscCancelsAPausedTurn(t *testing.T) {
	h, g := pausedHarness(t)
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.pump(func() bool { return !h.m.turn.running })
	if v := plain(h.m.View()); g.calls != 1 || !strings.Contains(v, "cancelled") {
		t.Fatalf("calls %d:\n%s", g.calls, v)
	}
}

func TestPauseWithNoTurnSaysSo(t *testing.T) {
	h := newHarness(t)
	h.keys("/pause")
	h.enter()
	if h.m.status != "no turn is running to pause" || h.m.opts.Agent.PauseState() != agent.PauseNone {
		t.Fatalf("status %q", h.m.status)
	}
}
