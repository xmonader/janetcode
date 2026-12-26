package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/llm"
)

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (h *harness) line(s string) {
	h.t.Helper()
	h.keys(s)
	h.enter()
}

// sideAnswered pumps until the side turn is over.
func (h *harness) sideAnswered() {
	h.t.Helper()
	h.pump(func() bool { return h.m.side != nil && !h.m.side.running })
}

func (h *harness) screen() string { return ansi.Strip(h.m.View()) }

// mainHarness has one main turn behind it, long enough to scroll.
func mainHarness(t *testing.T, more ...*llm.Response) *harness {
	t.Helper()
	long := strings.Repeat("a line of the main answer\n\n", 40)
	h := newHarness(t, append([]*llm.Response{said(long)}, more...)...)
	h.line("main question")
	h.pump(func() bool { return !h.m.turn.running })
	return h
}

func TestSideConversationLeavesTheMainOneAsItWas(t *testing.T) {
	h := mainHarness(t, said("side answer one"), said("side answer two"))
	h.update(tea.KeyMsg{Type: tea.KeyPgUp})
	before := jsonOf(t, h.m.opts.Agent.Messages)
	offset, pinned, screen := h.m.viewport.YOffset, h.m.pinned, h.screen()
	if pinned || offset == 0 {
		t.Fatalf("the test needs a scrolled view: offset %d pinned %v", offset, pinned)
	}
	mainTranscript := h.m.transcript

	h.line("/side what about this?")
	h.sideAnswered()
	for _, want := range []string{"side answer one", "SIDE ·", "side conversation · /side done leaves"} {
		if !strings.Contains(h.screen(), want) {
			t.Errorf("the screen lacks %q:\n%s", want, h.screen())
		}
	}
	// The prompt box still says so while something is typed into it.
	h.keys("half typed")
	if !strings.Contains(h.screen(), "side conversation · /side done leaves") {
		t.Errorf("typing hid the side mark:\n%s", h.screen())
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.line("and then?")
	h.sideAnswered()
	h.line("/side")
	if !strings.Contains(h.screen(), "you are in a side conversation") {
		t.Errorf("/side alone:\n%s", h.screen())
	}
	h.line("/side done")

	if h.m.side != nil || h.m.transcript != mainTranscript {
		t.Fatal("still in the side conversation")
	}
	if h.m.viewport.YOffset != offset || h.m.pinned != pinned {
		t.Errorf("scroll = %d/%v, want %d/%v", h.m.viewport.YOffset, h.m.pinned, offset, pinned)
	}
	for _, e := range h.m.transcript.entries {
		if strings.Contains(e.text, "side answer") || strings.Contains(e.text, "and then?") {
			t.Errorf("the main transcript holds %q", e.text)
		}
	}
	if got := jsonOf(t, h.m.opts.Agent.Messages); got != before {
		t.Errorf("main history changed:\n%s", got)
	}
	// The transcript rows are the same; only the status line reports.
	rows := func(s string) string { return strings.Join(strings.Split(s, "\n")[:20], "\n") }
	if rows(h.screen()) != rows(screen) {
		t.Errorf("screen:\n%s\nwant:\n%s", h.screen(), screen)
	}
}

func TestSideKeepShowsThenAddsTheLastAnswer(t *testing.T) {
	h := mainHarness(t, said("first answer"), said("the one to keep"))
	n := len(h.m.opts.Agent.Messages)
	h.line("/side one")
	h.sideAnswered()
	h.line("two")
	h.sideAnswered()

	h.line("/side keep")
	if h.m.side == nil || len(h.m.opts.Agent.Messages) != n {
		t.Fatal("the first keep must only show")
	}
	if !strings.Contains(h.screen(), "would be added") || !strings.Contains(h.screen(), "the one to keep") {
		t.Errorf("preview:\n%s", h.screen())
	}
	h.line("/side keep")
	if h.m.side != nil {
		t.Fatal("still inside")
	}
	added := jsonOf(t, h.m.opts.Agent.Messages[n:])
	if !strings.Contains(added, "the one to keep") || strings.Contains(added, "first answer") {
		t.Errorf("added: %s", added)
	}
}

func TestSideEscTwiceLeaves(t *testing.T) {
	h := mainHarness(t)
	h.line("/side")
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.side == nil {
		t.Fatal("one esc must not discard")
	}
	if !strings.Contains(h.screen(), sideEscArmed) {
		t.Errorf("no hint:\n%s", h.screen())
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.side != nil {
		t.Fatal("two escs did not leave")
	}
	if strings.Contains(h.screen(), sideEscArmed) {
		t.Errorf("the hint stayed:\n%s", h.screen())
	}
}

// Every way of touching the main conversation from inside is refused.
func TestSideRefusesWhatWouldTouchTheMainConversation(t *testing.T) {
	h := mainHarness(t)
	ag := h.m.opts.Agent
	h.line("/side")
	before := jsonOf(t, ag.Messages)
	sess, events, settings := h.m.opts.Session, h.m.opts.Session.EventCount(), jsonOf(t, ag.Settings().Model)
	mode := h.m.statusMode()
	for _, c := range []string{"/undo", "/redo", "/retry", "/compact", "/compact-fast", "/clear", "/new",
		"/resume", "/sessions", "/fork", "/model other", "/goal ship it", "/loop 5m go", "/btw q",
		"/checkpoints", "/yolo", "/pin x", "/todos", "/effort high", "/connect", "!echo hi"} {
		h.line(c)
		if h.m.side == nil {
			t.Fatalf("%s left the side conversation", c)
		}
		last := h.m.transcript.entries[len(h.m.transcript.entries)-1]
		if last.kind != entryError {
			t.Errorf("%s was not refused: %q", c, last.text)
		}
		h.m.input.Reset()
		if h.m.picker != nil || h.m.turn.running || h.m.ov.kind != "" || h.m.connect != nil {
			t.Fatalf("%s started something", c)
		}
	}
	h.update(tea.KeyMsg{Type: tea.KeyShiftTab})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if h.m.statusMode() != mode {
		t.Errorf("shift+tab changed the mode to %s", h.m.statusMode())
	}
	if got := jsonOf(t, ag.Messages); got != before {
		t.Errorf("main history changed: %s", got)
	}
	if h.m.opts.Session != sess || sess.EventCount() != events || jsonOf(t, ag.Settings().Model) != settings {
		t.Error("the session or model changed")
	}
}

// What the harness would send or print for the main conversation while the
// side one is open stays out of the side one and is not sent beside it.
func TestSideHoldsBackTheMainConversation(t *testing.T) {
	h := mainHarness(t, said("answered the loop"))
	n := len(h.m.opts.Agent.Messages)
	h.line("/side")
	h.update(cronFireMsg{id: "l1", prompt: "tick"})
	h.update(btwMsg{q: "earlier", a: "late btw answer"})
	h.m.submit("a harness prompt")
	if h.m.turn.running || len(h.m.opts.Agent.Messages) != n {
		t.Fatal("a main turn started beside the side conversation")
	}
	if strings.Contains(h.screen(), "late btw answer") {
		t.Errorf("a main report landed in the side transcript:\n%s", h.screen())
	}
	h.line("/side done")
	if !strings.Contains(h.screen(), "a harness prompt") {
		t.Errorf("the held prompt was not sent on leaving:\n%s", h.screen())
	}
	h.pump(func() bool { return !h.m.turn.running })
	found := false
	for _, e := range h.m.transcript.entries {
		found = found || strings.Contains(e.text, "late btw answer")
	}
	if !found {
		t.Error("the /btw answer is not in the main transcript")
	}
}

func TestSideWaitsForTheTurn(t *testing.T) {
	h := mainHarness(t)
	h.m.turn.running = true
	h.line("/side hello")
	h.m.turn.running = false
	if h.m.side != nil {
		t.Fatal("opened beside a running turn")
	}
	if !strings.Contains(h.screen(), "/side waits for the turn to finish") {
		t.Errorf("screen:\n%s", h.screen())
	}
}

func TestSideHoldsACredential(t *testing.T) {
	h := mainHarness(t, said("ok"))
	h.line("/side")
	key := "ghp_" + strings.Repeat("a1B2c3D4e5", 4)[:36]
	h.line("why is " + key + " refused?")
	if h.m.holding == nil {
		t.Fatal("the credential was not held")
	}
	h.update(tea.KeyMsg{Type: tea.KeyDown}) // send redacted
	h.enter()
	h.sideAnswered()
	reqs := h.m.opts.Agent.Provider.(*scripted).reqs()
	sent := jsonOf(t, reqs[len(reqs)-1].Messages)
	if strings.Contains(sent, key) {
		t.Errorf("the key was sent: %s", sent)
	}
}

// A draft, a cancelled answer and a late reply from a conversation already
// left: none of them reaches the main view.
func TestSideLeftWhileAnswering(t *testing.T) {
	h := mainHarness(t)
	held := &blocking{started: make(chan struct{})}
	h.m.opts.Agent.Provider = held
	n := len(h.m.opts.Agent.Messages)
	h.line("/side slow one")
	<-held.started
	h.line("/side done")
	if h.m.side != nil {
		t.Fatal("still inside")
	}
	entries := len(h.m.transcript.entries)
	for deadline := time.After(5 * time.Second); ; {
		select {
		case msg := <-h.msgs:
			h.update(msg)
			if _, done := msg.(sideDoneMsg); !done {
				continue
			}
		case <-deadline:
			t.Fatal("the side turn was not cancelled")
		}
		break
	}
	if len(h.m.transcript.entries) != entries || len(h.m.opts.Agent.Messages) != n {
		t.Error("the cancelled side turn reached the main conversation")
	}
}
