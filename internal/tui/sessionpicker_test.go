package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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

// rowLine is the listing line naming text, "" when none does.
func rowLine(h *harness, text string) string {
	for _, l := range strings.Split(plain(h.m.View()), "\n") {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

// highlight moves the picker's highlight to the row naming text.
func highlight(t *testing.T, h *harness, text string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		if strings.Contains(rowLine(h, text), "▸") {
			return
		}
		h.update(tea.KeyMsg{Type: tea.KeyDown})
	}
	t.Fatalf("no row %q to highlight:\n%s", text, plain(h.m.View()))
}

// /title renamed only the session you were in; any other had to be
// resumed first. ctrl+r in the picker renames the highlighted one where
// it stands, and the title is on disk afterwards.
func TestResumePickerRenamesInPlace(t *testing.T) {
	h := newHarness(t)
	other := pastSession(t, h, "old name", llm.TextMessage(llm.RoleUser, "hi"))
	h.keys("/resume")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "ctrl+r rename") {
		t.Fatalf("the footer does not name the rename key:\n%s", v)
	}
	highlight(t, h, "old name")

	// esc leaves the old title.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
	if v := plain(h.m.View()); !strings.Contains(v, "new title › old name") || !strings.Contains(v, "esc keeps the old one") {
		t.Fatalf("rename field:\n%s", v)
	}
	h.keys(" typed")
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.picker == nil {
		t.Fatal("esc in the rename field closed the picker")
	}
	if v := plain(h.m.View()); !strings.Contains(v, "rename cancelled") || !strings.Contains(v, "old name") || strings.Contains(v, "typed") {
		t.Fatalf("after esc:\n%s", v)
	}

	// An empty title is refused.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlU})
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "cannot be empty") || !strings.Contains(v, "old name") {
		t.Fatalf("empty title:\n%s", v)
	}

	// enter stores it: on screen, on disk, and the picker stays open. A
	// pasted line break and an escape sequence do not reach the title.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlU})
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("the\nlexer rewrite\x1b"), Paste: true})
	h.enter()
	if h.m.picker == nil {
		t.Fatal("renaming closed the picker")
	}
	v := plain(h.m.View())
	if !strings.Contains(v, "renamed to") || rowLine(h, "lexer rewrite") == "" || strings.Contains(v, "old name") {
		t.Fatalf("after rename:\n%s", v)
	}
	got, _, err := session.Open(dirOf(h.m.opts.Session), other.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(got.Meta.Title, "\n\x1b") || !strings.Contains(got.Meta.Title, "lexer rewrite") {
		t.Fatalf("stored title = %q", got.Meta.Title)
	}
	// The new title is what the search finds.
	h.keys("lexer")
	if rowLine(h, "lexer rewrite") == "" {
		t.Fatalf("search does not find the new title:\n%s", plain(h.m.View()))
	}
}

// The session being run is renamed through its own handle, like /title,
// so its metadata in memory does not go stale and overwrite the file.
func TestResumePickerRenamesTheCurrentSession(t *testing.T) {
	h := newHarness(t)
	pastSession(t, h, "another", llm.TextMessage(llm.RoleUser, "hi"))
	said := llm.TextMessage(llm.RoleUser, "what we are doing now")
	if _, err := h.m.opts.Session.Append(session.Event{Type: session.TypeUserMessage, Surface: true, Message: &said}); err != nil {
		t.Fatal(err)
	}
	h.keys("/resume")
	h.enter()
	highlight(t, h, "current")
	h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlU})
	h.keys("here and now")
	h.enter()
	if got := h.m.opts.Session.Title(); got != "here and now" {
		t.Fatalf("current session title = %q", got)
	}
	if rowLine(h, "here and now") == "" {
		t.Fatalf("the list does not show the new title:\n%s", plain(h.m.View()))
	}
}

// A session another janetcode has open is not rewritten under it.
func TestResumePickerRenameRefusesAHeldSession(t *testing.T) {
	h := newHarness(t)
	other := pastSession(t, h, "busy one", llm.TextMessage(llm.RoleUser, "hi"))
	if err := other.Acquire(); err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	h.keys("/resume")
	h.enter()
	highlight(t, h, "busy one")
	h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
	h.keys("!")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "rename failed") || rowLine(h, "busy one!") != "" {
		t.Fatalf("held session renamed:\n%s", v)
	}
}

// ctrl+d deletes the highlighted session after a y/n, with the files it
// owns beside it; anything but y keeps it.
func TestResumePickerDeletesAfterConfirm(t *testing.T) {
	h := newHarness(t)
	doomed := pastSession(t, h, "throwaway", llm.TextMessage(llm.RoleUser, "scratch"))
	pastSession(t, h, "keeper", llm.TextMessage(llm.RoleUser, "important"))
	undo := doomed.UndoPath()
	if err := os.WriteFile(undo, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.keys("/resume")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "ctrl+d delete") {
		t.Fatalf("the footer does not name the delete key:\n%s", v)
	}
	highlight(t, h, "throwaway")

	// n and esc both keep it.
	for _, no := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("n")}, {Type: tea.KeyEsc}} {
		h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
		if v := plain(h.m.View()); !strings.Contains(v, "delete throwaway? y/n") || !strings.Contains(v, "y deletes it") {
			t.Fatalf("no confirmation asked:\n%s", v)
		}
		h.update(no)
		if h.m.picker == nil {
			t.Fatalf("%s at the question closed the picker", no)
		}
		if v := plain(h.m.View()); !strings.Contains(v, "kept throwaway") || rowLine(h, "throwaway") == "" {
			t.Fatalf("after %s:\n%s", no, v)
		}
		if _, err := os.Stat(doomed.Path()); err != nil {
			t.Fatalf("%s deleted the session: %v", no, err)
		}
	}

	h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
	h.keys("y")
	v := plain(h.m.View())
	if !strings.Contains(v, "deleted throwaway") || rowLine(h, "scratch") != "" || !strings.Contains(v, "keeper") {
		t.Fatalf("after y:\n%s", v)
	}
	for _, p := range []string{doomed.Path(), undo} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the delete: %v", p, err)
		}
	}
	// The highlight moved to a row that is still there, and enter
	// resumes it.
	h.enter()
	if h.m.picker != nil || h.m.opts.Session.Meta.ID == doomed.Meta.ID {
		t.Fatalf("enter after a delete: picker %v, session %s", h.m.picker != nil, h.m.opts.Session.Meta.ID)
	}
}

// The session being run, one another janetcode holds, and one a
// background run is still writing to are refused before any question.
func TestResumePickerRefusesToDeleteSessionsInUse(t *testing.T) {
	h := newHarness(t)
	said := llm.TextMessage(llm.RoleUser, "what we are doing now")
	if _, err := h.m.opts.Session.Append(session.Event{Type: session.TypeUserMessage, Surface: true, Message: &said}); err != nil {
		t.Fatal(err)
	}
	bg := pastSession(t, h, "running in background", llm.TextMessage(llm.RoleUser, "go"))
	if err := bg.WritePID(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	held := pastSession(t, h, "open elsewhere", llm.TextMessage(llm.RoleUser, "hi"))
	if err := held.Acquire(); err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	h.keys("/resume")
	h.enter()
	for _, c := range []struct{ row, why, path string }{
		{"current", "the session you are in", h.m.opts.Session.Path()},
		{"running in background", "background run still going", bg.Path()},
		{"open elsewhere", "open in a running janetcode", held.Path()},
	} {
		highlight(t, h, c.row)
		h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
		v := plain(h.m.View())
		if strings.Contains(v, "y/n") || !strings.Contains(strings.Join(strings.Fields(v), " "), c.why) {
			t.Fatalf("%s: not refused up front:\n%s", c.row, v)
		}
		h.keys("y") // a y after a refusal is just a search letter
		if _, err := os.Stat(c.path); err != nil {
			t.Fatalf("%s was deleted: %v", c.row, err)
		}
		h.update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
}

// The rename field, the delete question and the snippet line live inside
// the picker box: on a narrow terminal, and in plain mode, they must not
// widen it past the screen or break the drawing.
func TestResumePickerStatusLineFitsNarrowAndPlain(t *testing.T) {
	for _, plainMode := range []bool{false, true} {
		h := newHarness(t)
		h.m.opts.Plain = plainMode
		pastSession(t, h, "a rather long session title that goes on and on", llm.TextMessage(llm.RoleUser, "the snippet word zebra sits in a long line of conversation text"))
		h.keys("/resume")
		h.enter()
		searchPicker(h, "zebra")
		check := func(state string) {
			for _, w := range []int{20, 40, 60} {
				h.update(tea.WindowSizeMsg{Width: w, Height: 20})
				v := h.m.View()
				for _, l := range strings.Split(v, "\n") {
					if lw := lipgloss.Width(l); lw > w {
						t.Fatalf("plain=%v %s at width %d: a line is %d wide:\n%s", plainMode, state, w, lw, plain(v))
					}
				}
				if plainMode && strings.ContainsAny(plain(v), "›▸─╭") {
					t.Fatalf("plain mode %s draws non-ASCII glyphs:\n%s", state, plain(v))
				}
			}
			h.update(tea.WindowSizeMsg{Width: 100, Height: 30})
		}
		check("snippet")
		h.update(tea.KeyMsg{Type: tea.KeyCtrlR})
		check("renaming")
		h.update(tea.KeyMsg{Type: tea.KeyEsc})
		h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
		check("confirming")
		h.update(tea.KeyMsg{Type: tea.KeyEsc})
	}
}
