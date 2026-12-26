package tui

import (
	"io"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
)

// recorder keeps what Bubble Tea's own input reader made of some bytes.
type recorder struct {
	got  *[]tea.Msg
	want int
}

func (r recorder) Init() tea.Cmd { return nil }
func (r recorder) View() string  { return "" }
func (r recorder) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.WindowSizeMsg:
		return r, nil
	}
	*r.got = append(*r.got, msg)
	if len(*r.got) == r.want {
		return r, tea.Quit
	}
	return r, nil
}

func readKeys(t *testing.T, in string, want int) []tea.Msg {
	t.Helper()
	var got []tea.Msg
	_, err := tea.NewProgram(recorder{&got, want}, tea.WithInput(strings.NewReader(in)),
		tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler()).Run()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The bytes a configured terminal sends for Shift+Enter break the line.
func TestShiftEnterSequences(t *testing.T) {
	for _, seq := range []string{"\x1b[13;2u", "\x1b[27;2;13~", "\x1b[13;130u", "\x1b\r"} {
		h := newHarness(t)
		h.keys("one")
		for _, msg := range readKeys(t, seq, 1) {
			h.update(msg)
		}
		h.keys("two")
		if got := h.m.input.Value(); got != "one\ntwo" {
			t.Errorf("%q: input = %q", seq, got)
		}
	}
	// Other keys the reader does not know are left alone.
	for _, msg := range readKeys(t, "\x1b[13;5u", 1) {
		if isShiftEnter(msg) {
			t.Error("ctrl+enter read as shift+enter")
		}
	}
}

func TestShiftEnterDoesNotAnswerADialog(t *testing.T) {
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn})
	h.m.openPicker(&picker{title: "t", rows: []row{{cells: []string{"a"}}}, choose: func(row, string) tea.Cmd {
		t.Error("shift+enter chose a row")
		return nil
	}})
	h.update(readKeys(t, "\x1b[13;2u", 1)[0])
	if h.m.picker == nil || h.m.input.Value() != "" {
		t.Errorf("picker %v, input %q", h.m.picker, h.m.input.Value())
	}
}
