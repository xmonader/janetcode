package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// tapTool runs a test's function as a tool call, so a pause can be asked for
// while a tool is running.
type tapTool struct{ fn func() }

func (tapTool) Name() string            { return "tap" }
func (tapTool) Description() string     { return "taps" }
func (tapTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (tapTool) Mutating() bool          { return false }
func (p tapTool) Run(context.Context, json.RawMessage) (string, error) {
	p.fn()
	return "tapped", nil
}

func pausingAgent(tap func(a *Agent)) (*Agent, *fake, *countingAwake) {
	f := &fake{responses: []*llm.Response{toolCall("t1", "tap", `{}`), text("done")}}
	awake := &countingAwake{}
	a := &Agent{Provider: f, Model: "m", System: "sys", KeepAwake: true, Awake: awake}
	a.Tools = tool.NewRegistry(tapTool{func() { tap(a) }})
	return a, f, awake
}

func waitPaused(t *testing.T, a *Agent) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); a.PauseState() != Paused; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the turn never paused")
		}
	}
}

func TestPauseHoldsBeforeTheNextModelCallAndResumes(t *testing.T) {
	// The same turn unpaused says what the requests should be.
	plain, pf, _ := pausingAgent(func(*Agent) {})
	if err := plain.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}

	a, f, awake := pausingAgent(func(a *Agent) {
		if st, ok := a.TogglePause(); !ok || st != PausePending {
			t.Errorf("toggle = %v %v", st, ok)
		}
	})
	done := make(chan error, 1)
	// Said once the hold is in place, the machine's included.
	held := make(chan struct{})
	go func() {
		done <- a.Run(context.Background(), "go", func(e Event) {
			if e.Kind == EvPhase && e.Text == "paused" {
				close(held)
			}
		})
	}()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never paused")
	}
	time.Sleep(20 * time.Millisecond)
	if len(f.requests) != 1 {
		t.Fatalf("%d model calls while paused, want 1", len(f.requests))
	}
	if awake.holds != 1 || awake.releases != 1 {
		t.Fatalf("paused: holds=%d releases=%d, want the machine free to sleep", awake.holds, awake.releases)
	}
	if got := a.PauseStatus(); got != "paused · /pause resumes" {
		t.Fatalf("status %q", got)
	}
	if a.PausedTotal() < 20*time.Millisecond {
		t.Fatalf("paused total %v", a.PausedTotal())
	}
	if st, ok := a.TogglePause(); !ok || st != PauseNone {
		t.Fatalf("resume = %v %v", st, ok)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(pf.requests[1].Messages)
	got, _ := json.Marshal(f.requests[1].Messages)
	if string(got) != string(want) {
		t.Fatalf("after a pause the model was sent\n%s\nwant\n%s", got, want)
	}
	if awake.holds != 2 || awake.releases != 2 {
		t.Fatalf("holds=%d releases=%d, want 2 each", awake.holds, awake.releases)
	}
	if a.Pausable() || a.PauseState() != PauseNone {
		t.Fatal("the finished turn still looks pausable")
	}
}

func TestCancelEndsAPausedTurn(t *testing.T) {
	a, f, awake := pausingAgent(func(a *Agent) { a.TogglePause() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, "go", nil) }()
	waitPaused(t, a)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled turn kept waiting")
	}
	if len(f.requests) != 1 || a.PauseState() != PauseNone || a.Pausable() {
		t.Fatalf("calls=%d state=%v", len(f.requests), a.PauseState())
	}
	if awake.holds != awake.releases {
		t.Fatalf("holds=%d releases=%d", awake.holds, awake.releases)
	}
}

func TestNotesSteeredWhilePausedGoWithTheNextCall(t *testing.T) {
	a, f, _ := pausingAgent(func(a *Agent) { a.TogglePause() })
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), "go", nil) }()
	waitPaused(t, a)
	a.Steer("use tabs")
	a.TogglePause()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(f.requests[1].Messages)
	if !strings.Contains(string(sent), "use tabs") {
		t.Fatalf("the note was not sent: %s", sent)
	}
}

func TestPauseWithoutANextCall(t *testing.T) {
	a := &Agent{Model: "m", Tools: tool.NewRegistry()}
	if st, ok := a.TogglePause(); ok || st != PauseNone || a.PauseStatus() != "" {
		t.Fatalf("toggled with no turn: %v %v", st, ok)
	}
	// Asked during the last call: nothing is left to hold, and it is said.
	f := &fake{responses: []*llm.Response{text("done")}}
	a.Provider = f
	evs, emit := collect()
	toggled := false
	if err := a.Run(context.Background(), "hi", func(e Event) {
		if !toggled && e.Kind == EvText {
			toggled = true
			a.TogglePause()
		}
		emit(e)
	}); err != nil {
		t.Fatal(err)
	}
	if !toggled {
		t.Skip("the fake streamed no text")
	}
	said := false
	for _, e := range *evs {
		said = said || e.Kind == EvNotice && strings.Contains(e.Text, "before it could pause")
	}
	if !said || a.PauseState() != PauseNone {
		t.Fatalf("lapsed pause not said: %v", *evs)
	}
}

// A toggle before the pause takes hold takes it back.
func TestPauseTakenBackBeforeItHolds(t *testing.T) {
	a, f, _ := pausingAgent(func(a *Agent) {
		a.TogglePause()
		if st, ok := a.TogglePause(); !ok || st != PauseNone {
			t.Errorf("second toggle = %v %v", st, ok)
		}
	})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("calls = %d", len(f.requests))
	}
}

// A pause that outlasts the provider's cache says so, for an endpoint that
// was seen to cache.
func TestPauseStatusSaysTheCacheExpired(t *testing.T) {
	a := &Agent{Model: "m"}
	a.pause.active, a.pause.state = true, Paused
	a.clock = cacheClock{used: time.Now().Add(-2 * cacheTTLUnknown)}
	if got := a.PauseStatus(); got != "paused · /pause resumes" {
		t.Fatalf("an endpoint that never cached: %q", got)
	}
	a.clock.reports = true
	if got := a.PauseStatus(); got != "paused · /pause resumes · prompt cache likely expired" {
		t.Fatalf("status %q", got)
	}
}
