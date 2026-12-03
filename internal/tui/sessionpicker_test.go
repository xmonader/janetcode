package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// pastSession stores a finished conversation beside the harness's own
// session, in its working directory, so /resume lists it.
func pastSession(t *testing.T, h *harness, title string, msgs ...llm.Message) *session.Session {
	t.Helper()
	s, err := session.New(dirOf(h.m.opts.Session), h.m.opts.Cwd, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		typ := session.TypeUserMessage
		if msgs[i].Role == llm.RoleAssistant {
			typ = session.TypeAssistant
		}
		if _, err := s.Append(session.Event{Type: typ, Surface: true, Message: &msgs[i]}); err != nil {
			t.Fatal(err)
		}
	}
	if title != "" {
		if err := s.SetTitle(title); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// searchPicker types query into the open picker and waits for the
// conversation text the first search reads in the background.
func searchPicker(h *harness, query string) {
	h.keys(query)
	h.pump(func() bool { return !strings.Contains(plain(h.m.View()), "also searching what was said") })
}

// The resume search used to match only ids and titles, so a session
// whose title said nothing about the thing you remembered discussing was
// unfindable. It now looks in what was said, and shows where.
func TestResumePickerSearchesWhatWasSaid(t *testing.T) {
	h := newHarness(t)
	toolTalk := llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "t1", Text: "a file that mentions walrus"}}}
	pastSession(t, h, "refactor the build",
		llm.TextMessage(llm.RoleUser, "why is the build slow"),
		llm.TextMessage(llm.RoleAssistant, "The flux capacitor needs plutonium to link faster."),
		toolTalk,
	)
	pastSession(t, h, "unrelated chat", llm.TextMessage(llm.RoleUser, "hello there"))
	h.keys("/resume")
	h.enter()
	if h.m.picker == nil {
		t.Fatal("/resume should open the picker")
	}
	if h.m.picker.searched {
		t.Fatal("opening the picker read the conversations before anyone searched")
	}

	searchPicker(h, "plutonium")
	v := plain(h.m.View())
	if !strings.Contains(v, "refactor the build") || strings.Contains(v, "unrelated chat") {
		t.Fatalf("search did not find the session by what was said:\n%s", v)
	}
	if !strings.Contains(v, "in conversation") {
		t.Fatalf("the row does not say why it matched:\n%s", v)
	}
	if !strings.Contains(v, "said: The flux capacitor needs plutonium") {
		t.Fatalf("no snippet of the match:\n%s", v)
	}

	// Every word has to match somewhere, title and text together.
	searchPicker(h, " build")
	if v := plain(h.m.View()); !strings.Contains(v, "refactor the build") {
		t.Fatalf("a title word plus a said word should match:\n%s", v)
	}

	// Tool output is not conversation: a word only a tool printed finds
	// nothing.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlU})
	searchPicker(h, "walrus")
	if v := plain(h.m.View()); !strings.Contains(v, "nothing matches") {
		t.Fatalf("tool output was searched:\n%s", v)
	}

	// A title match still works and shows no snippet: the row shows it.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlU})
	searchPicker(h, "unrelated")
	v = plain(h.m.View())
	if !strings.Contains(v, "unrelated chat") || strings.Contains(v, "said:") || strings.Contains(v, "in conversation") {
		t.Fatalf("title match:\n%s", v)
	}

	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.picker != nil {
		t.Fatal("esc should close the picker")
	}
}

// Closing the picker before the background read comes back must not
// bring it back or break the next one.
func TestResumePickerSearchResultAfterClose(t *testing.T) {
	h := newHarness(t)
	pastSession(t, h, "first", llm.TextMessage(llm.RoleUser, "talk about zebras"))
	h.keys("/resume")
	h.enter()
	h.keys("z")
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	var msg tea.Msg
	select {
	case msg = <-h.msgs:
	case <-time.After(10 * time.Second):
		t.Fatal("typing a search started no background read")
	}
	if _, ok := msg.(sessionTextMsg); !ok {
		t.Fatalf("expected the conversation text, got %T", msg)
	}
	h.update(msg)
	if h.m.picker != nil {
		t.Fatal("a late search result reopened the picker")
	}
	h.keys("/resume")
	h.enter()
	searchPicker(h, "zebras")
	if v := plain(h.m.View()); !strings.Contains(v, "said: talk about zebras") {
		t.Fatalf("the next picker's search:\n%s", v)
	}
}
