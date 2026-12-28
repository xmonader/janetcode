package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
)

var (
	keyUpArrow   = tea.KeyMsg{Type: tea.KeyUp}
	keyDownArrow = tea.KeyMsg{Type: tea.KeyDown}
)

func unanswered(t *testing.T, reply chan verdict, why string) {
	t.Helper()
	select {
	case v := <-reply:
		t.Fatalf("%s answered the prompt with %v", why, v.d)
	default:
	}
}

func answered(t *testing.T, reply chan verdict, want agent.Decision) {
	t.Helper()
	select {
	case v := <-reply:
		if v.d != want {
			t.Fatalf("answered %v, want %v", v.d, want)
		}
	default:
		t.Fatal("the prompt was not answered")
	}
}

// ready puts the prompt past the moment it appeared in.
func ready(h *harness) {
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	h.m.lastTyped = time.Time{}
}

// Enter is what sends a message, so one pressed as the question appears
// approves nothing, and neither does the next of a hurried pair.
func TestEnterDoesNotAnswerAsThePromptAppears(t *testing.T) {
	h := newHarness(t)
	h.m.lastTyped = time.Time{}
	reply := putUp(h, bashCall("rm -rf build"))
	h.enter()
	unanswered(t, reply, "enter as the prompt appeared")
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	h.enter()
	unanswered(t, reply, "enter straight after a held one")
	h.m.pending.heldAt = time.Now().Add(-time.Second)
	h.enter()
	answered(t, reply, agent.Allow)
}

func TestEnterDoesNotAnswerJustAfterTyping(t *testing.T) {
	h := newHarness(t)
	reply := putUp(h, bashCall("ls"))
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	h.m.lastTyped = time.Now()
	h.enter()
	unanswered(t, reply, "enter just after typing")
}

// A message waiting under the prompt may be what enter was for, however
// long the pause: it answers only once the arrows show a choice is made.
func TestEnterDoesNotAnswerOverAWaitingMessage(t *testing.T) {
	h := newHarness(t)
	h.keys("and then run the tests")
	h.m.lastTyped = time.Time{}
	reply := putUp(h, bashCall("ls"))
	ready(h)
	h.enter()
	unanswered(t, reply, "enter over a waiting message")
	if v := plain(h.m.View()); !strings.Contains(v, "your message is kept") {
		t.Errorf("nothing says why enter did not answer:\n%s", v)
	}
	h.update(keyDownArrow)
	h.update(keyUpArrow)
	h.enter()
	answered(t, reply, agent.Allow)
}

// Arrows pressed while the message is still being typed move nothing.
func TestArrowsWaitForTheTypingToStop(t *testing.T) {
	h := newHarness(t)
	h.keys("half a")
	reply := putUp(h, bashCall("ls"))
	h.update(keyDownArrow)
	if h.m.pending.row != 0 || h.m.pending.picked {
		t.Fatal("an arrow typed over the prompt moved the choice")
	}
	unanswered(t, reply, "an arrow")
}

func TestEnterTakesTheHighlightedChoice(t *testing.T) {
	for name, c := range map[string]struct {
		downs int
		want  agent.Decision
	}{"once": {0, agent.Allow}, "session": {1, agent.AllowSession}, "always": {2, agent.AllowAlways}, "stop": {4, agent.Deny}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			call := bashCall("go test ./...")
			call.Rule = "bash(go test *)"
			reply := putUp(h, call)
			ready(h)
			for range c.downs {
				h.update(keyDownArrow)
			}
			h.enter()
			answered(t, reply, c.want)
		})
	}
	h := newHarness(t)
	reply := putUp(h, bashCall("ls"))
	ready(h)
	h.update(keyUpArrow) // wraps to the last, then back to "No"
	h.update(keyUpArrow)
	h.enter()
	if !h.m.denying {
		t.Fatal("enter on No did not ask why")
	}
	unanswered(t, reply, "choosing No")
}

// Each question offers what the answer really does.
func TestChoicesAreWordedByWhatTheyGrant(t *testing.T) {
	base := func() agent.ToolCall {
		c := bashCall("python3 -m unittest")
		c.Rule = "bash(python3 *)"
		return c
	}
	for name, c := range map[string]struct {
		change func(*agent.ToolCall)
		want   []string
	}{
		"plain": {func(*agent.ToolCall) {}, []string{"Allow this once|y", "Allow bash until I quit|a", "Always allow python3 *|r", "No, and say why|n", "Stop here|c"}},
		"guarded": {func(c *agent.ToolCall) { c.OnceOnly = true },
			[]string{"Allow this once|y", "No, and say why|n", "Stop here|c"}},
		"managed policy": {func(c *agent.ToolCall) { c.NoSave = true },
			[]string{"Allow this once|y", "Allow bash until I quit|a", "No, and say why|n", "Stop here|c"}},
		"new host": {func(c *agent.ToolCall) { c.OnceOnly, c.KeepsHost, c.Rule = true, true, "" },
			[]string{"Allow, and this host until I quit|y", "No, and say why|n", "Stop here|c"}},
		"subagent": {func(c *agent.ToolCall) { c.Subagent = true },
			[]string{"Allow this once|y", "Allow bash for this subagent|a", "Allow python3 *, this subagent only|r", "No, and say why|n", "Stop here|c"}},
		"no rule": {func(c *agent.ToolCall) { c.Rule = "" },
			[]string{"Allow this once|y", "Allow bash until I quit|a", "No, and say why|n", "Stop here|c"}},
		"whole tool": {func(c *agent.ToolCall) { c.Name, c.Rule = "mcp__gh__open", "mcp__gh__open" },
			[]string{"Allow this once|y", "Allow mcp__gh__open until I quit|a", "Always allow every mcp__gh__open|r", "No, and say why|n", "Stop here|c"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			call := base()
			c.change(&call)
			putUp(h, call)
			var got []string
			for _, ch := range h.m.choices() {
				got = append(got, ch.label+"|"+ch.key)
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("choices:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// The question is answerable in a small window: every row fits, the frame
// is the window, and what enter takes is on screen.
func TestChoicesFitSmallWindows(t *testing.T) {
	long := "python3 -m unittest discover -s " + strings.Repeat("very/long/", 12) + " -v"
	for _, size := range [][2]int{{110, 38}, {60, 18}, {60, 14}, {40, 12}} {
		h := newHarness(t)
		h.update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		call := bashCall(long)
		call.Rule = "bash(python3 *)"
		call.Rungs = []agent.RuleRung{{Rule: "bash(" + long + ")"}, {Rule: "bash(python3 *)"}}
		call.RuleIndex = 1
		call.Why, call.Brief = "permission mode Ask", "Ask mode checks edits and commands · /auto asks less"
		putUp(h, call)
		for row := range 5 {
			v := plain(h.m.View())
			lines := strings.Split(v, "\n")
			if len(lines) > size[1] {
				t.Fatalf("%v: frame is %d rows:\n%s", size, len(lines), v)
			}
			for _, l := range lines {
				if lipgloss.Width(l) > size[0] {
					t.Fatalf("%v: line is %d wide: %q", size, lipgloss.Width(l), l)
				}
			}
			want := "▸ " + h.m.choices()[row].label
			if size[0] >= 60 && row != 2 && !strings.Contains(v, want) {
				t.Fatalf("%v: highlighted %q is not on screen:\n%s", size, want, v)
			}
			if !strings.Contains(v, "▸ ") || size[0] >= 60 && !strings.Contains(v, "╰") {
				t.Fatalf("%v: the choices were pushed off:\n%s", size, v)
			}
			h.update(keyDownArrow)
		}
		if size[0] == 60 && size[1] == 18 {
			if v := plain(h.m.View()); !strings.Contains(v, "Stop here") || !strings.Contains(v, "Allow this once") {
				t.Errorf("60x18 does not list the choices:\n%s", v)
			}
		}
	}
}

func TestShortWindowShowsTheHighlightedChoiceAndTheKeys(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 80, Height: 11})
	reply := putUp(h, bashCall("ls"))
	v := plain(h.m.View())
	for _, want := range []string{"▸ Allow this once", "↑↓ 1/4 · enter", "a all bash this session"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	ready(h)
	h.update(keyDownArrow)
	if v := plain(h.m.View()); !strings.Contains(v, "▸ Allow bash until I quit") {
		t.Fatalf("the moved highlight is not shown:\n%s", v)
	}
	h.enter()
	answered(t, reply, agent.AllowSession)
}

// The choices are taller than the input box: once answered, their rows go
// back to the conversation, and the box sits at the bottom again.
func TestAnsweringGivesTheChoicesRowsBack(t *testing.T) {
	h := newHarness(t)
	before := h.m.viewport.Height
	reply := putUp(h, bashCall("rm -rf build"))
	if h.m.viewport.Height >= before {
		t.Fatalf("the question took no rows: %d, was %d", h.m.viewport.Height, before)
	}
	h.keys("y")
	answered(t, reply, agent.Allow)
	if h.m.viewport.Height != before {
		t.Fatalf("the conversation has %d rows after the answer, had %d", h.m.viewport.Height, before)
	}
}
