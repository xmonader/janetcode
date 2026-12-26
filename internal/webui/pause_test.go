package webui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// gate holds its first call until released and then asks for a tool call, so
// the turn has a second model call to be paused before.
type gate struct {
	started, release chan struct{}
	calls            int
}

func (g *gate) Name() string { return "gate" }
func (g *gate) Stream(ctx context.Context, _ llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	g.calls++
	if g.calls > 1 {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "all done"), StopReason: llm.StopEndTurn}, nil
	}
	close(g.started)
	<-g.release
	return &llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "t1", Name: "nothing", Input: []byte(`{}`)}}},
		StopReason: llm.StopToolUse,
	}, nil
}

func TestPauseCommandHoldsTheTurnAndSaysSo(t *testing.T) {
	g := &gate{started: make(chan struct{}), release: make(chan struct{})}
	ag := &agent.Agent{Provider: g, Model: "m", Tools: tool.NewRegistry()}
	s := newServer(context.Background(), Options{Agent: ag, Provider: "fake", Cwd: t.TempDir()})

	if err := s.submit("/pause"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.entries); n == 0 || s.entries[n-1].Text != "no turn is running to pause" {
		t.Fatalf("entries %+v", s.entries)
	}
	if st := s.statusNow(); st.Pause != "" || st.Pausable {
		t.Fatalf("idle status %+v", st)
	}

	go s.startTurn("go")
	<-g.started
	if st := s.statusNow(); !st.Pausable || st.Pause != "" {
		t.Fatalf("running status %+v", st)
	}
	// Typed while the turn runs: it acts at once rather than queueing.
	if err := s.submit("/pause"); err != nil {
		t.Fatal(err)
	}
	if st := s.statusNow(); st.Pause != "pending" || !strings.Contains(st.Phase, "pausing after this step") || st.Queued != 0 {
		t.Fatalf("pending status %+v", st)
	}
	close(g.release)
	waitFor(t, func() bool { return ag.PauseState() == agent.Paused })
	before := s.statusNow()
	if before.Pause != "paused" || before.Phase != "paused · /pause resumes" || !before.Running {
		t.Fatalf("paused status %+v", before)
	}
	guest, ok := guestView(envelope{Type: "status", Status: &before})
	if !ok || guest.Status.Phase != "paused" {
		t.Fatalf("guest sees %+v", guest.Status)
	}
	time.Sleep(1100 * time.Millisecond)
	if after := s.statusNow(); after.Elapsed != before.Elapsed {
		t.Fatalf("elapsed went from %s to %s while paused", before.Elapsed, after.Elapsed)
	}
	if err := s.submit("/pause"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { busy, _ := s.busyQueued(); return !busy })
	if g.calls != 2 {
		t.Fatalf("calls %d", g.calls)
	}
}
