package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/xmonader/janetcode/internal/theme"
)

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	if _, err := parseHex(hex); err != nil {
		t.Fatal(err)
	}
	r, g, b := termenv.ConvertToRGB(termenv.RGBColor(hex)).LinearRgb()
	return 0.2126*r + 0.7152*g + 0.0722*b
}

// TestTextIsReadableOnEverySurface holds every builtin theme to 3:1 for what
// is read on a surface, over the background assumed for a terminal that does
// not say. Hints get a little less: in a few palettes they sit barely over
// 3:1 on that background before any surface.
func TestTextIsReadableOnEverySurface(t *testing.T) {
	for _, th := range theme.Builtins() {
		s := newStyles(th, false)
		if s.surf == (surfaces{}) {
			continue // ANSI colours: no surfaces are drawn
		}
		for _, dark := range []bool{true, false} {
			if !th.Adaptive() && th.Dark != dark {
				continue
			}
			side := func(c lipgloss.AdaptiveColor) string {
				if dark {
					return c.Dark
				}
				return c.Light
			}
			for _, on := range []struct {
				what       string
				text, over lipgloss.AdaptiveColor
				floor      float64
			}{
				{"faint text on a tool block", s.col.faint, s.surf.block, 2.8},
				{"faint text on a dialog", s.col.faint, s.surf.dialog, 2.8},
				{"dim text on the highlight", s.col.dim, s.surf.chosen, 3},
				{"the highlighted name", s.col.accent, s.surf.chosen, 3},
			} {
				a, b := luminance(t, side(on.text)), luminance(t, side(on.over))
				if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < on.floor {
					t.Errorf("%s (dark %v): %s is %.2f:1", th.Name, dark, on.what, ratio)
				}
			}
		}
	}
}

// TestASurfaceCoversTheWholeLine: the styles on the line end in resets, and
// none of them may leave a hole in it.
func TestASurfaceCoversTheWholeLine(t *testing.T) {
	was := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(was)
	block := lipgloss.AdaptiveColor{Light: "#eeeeee", Dark: "#222222"}
	const line = "\x1b[1mbold\x1b[0m then \x1b[31mred\x1b[m"

	lipgloss.SetColorProfile(termenv.TrueColor)
	got := on(block, line, 20)
	if w := ansi.StringWidth(got); w != 20 {
		t.Errorf("width %d, want 20", w)
	}
	row := parseRow(got)
	if len(row.cells) != 20 {
		t.Fatalf("%d cells are on the surface, want 20", len(row.cells))
	}
	for i, c := range row.cells {
		if !strings.Contains(c.pen, "48;2;") {
			t.Errorf("column %d has no background: %q", i, c)
		}
	}

	lipgloss.SetColorProfile(termenv.Ascii)
	if got := on(block, line, 20); got != line {
		t.Errorf("without colour the line changed: %q", got)
	}
}
