package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

func colourOn(t testing.TB) {
	was := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(was) })
}

// A dialog leaves the conversation in view around it, and a click there
// does nothing; with colours off the background stays blank.
func TestDialogKeepsTheConversationBehindIt(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	for i := range 40 {
		h.m.transcript.info(fmt.Sprintf("behind line %d 漢字漢字 %s", i, strings.Repeat("x", 100)))
	}
	h.m.refresh(false)
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p"), Alt: true})
	if h.m.picker == nil {
		t.Fatal("no palette")
	}
	if v := plain(h.m.View()); strings.Contains(v, "behind line") {
		t.Fatalf("colours off, yet the background is drawn:\n%s", v)
	}
	colourOn(t)
	v := h.m.View()
	if !strings.Contains(plain(v), "behind line 3") {
		t.Fatalf("the conversation is gone:\n%s", plain(v))
	}
	for i, l := range strings.Split(v, "\n") {
		if w := lipgloss.Width(l); w > 120 {
			t.Fatalf("row %d is %d wide", i, w)
		}
		if strings.Contains(plain(l), "│") && zoneInLine(l, 118) != "" {
			t.Fatalf("row %d: a click beside the box hits %q", i, zoneInLine(l, 118))
		}
	}
}

// What a frame with a dialog open costs, over a short session and a long one.
func BenchmarkDialogFrame(b *testing.B) {
	for _, n := range []int{10, 2000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			colourOn(b)
			dir := b.TempDir()
			m := newModel(Options{Agent: &agent.Agent{Tools: tool.NewRegistry(), Model: "m", Root: dir}, Provider: "fake", Cwd: dir, Version: "test"})
			m.Update(tea.WindowSizeMsg{Width: 110, Height: 38})
			for i := range n {
				m.transcript.user(fmt.Sprintf("question %d", i))
				m.transcript.info(strings.Repeat("answer text ", 40))
			}
			m.refresh(false)
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p"), Alt: true})
			if m.picker == nil {
				b.Fatal("no palette")
			}
			b.ResetTimer()
			for range b.N {
				_ = m.View()
			}
		})
	}
}
