package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// Surfaces are the quiet backgrounds that group what belongs together: a
// tool's block and what you typed on one, a dialog on the next, the row you
// are about to choose on a tint of the accent. They are mixed from the
// terminal's own background, so they stay a shade of it in any theme, and
// are absent where that cannot be done (sixteen colours, NO_COLOR).

// The background assumed when the terminal did not say.
const (
	assumedDark  = "#1e1e1e"
	assumedLight = "#ffffff"
)

type surfaces struct {
	block, dialog, chosen lipgloss.AdaptiveColor
	behind                lipgloss.AdaptiveColor // text under a dialog
}

// setSurfaces mixes them over the terminal's background, "" when unknown.
func (s *styles) setSurfaces(background string) {
	dark, light := assumedDark, assumedLight
	if c, ok := rgbOf(background); ok {
		if c[0]*0.3+c[1]*0.59+c[2]*0.11 < 128 {
			dark = background
		} else {
			light = background
		}
	}
	mix := func(over lipgloss.AdaptiveColor, frac float64) (lipgloss.AdaptiveColor, bool) {
		db, _ := rgbOf(dark)
		lb, _ := rgbOf(light)
		d, ok1 := mixHex(over.Dark, db, frac)
		l, ok2 := mixHex(over.Light, lb, frac)
		return lipgloss.AdaptiveColor{Light: l, Dark: d}, ok1 && ok2
	}
	ink := lipgloss.AdaptiveColor{Light: "#000000", Dark: "#ffffff"}
	chosen, ok := mix(s.col.accent, 0.18)
	if !ok || s.ansiOnly {
		s.surf = surfaces{}
		return
	}
	s.surf.chosen = chosen
	s.surf.block, _ = mix(ink, 0.03)
	s.surf.dialog, _ = mix(ink, 0.045)
	s.surf.behind, _ = mix(ink, 0.24)
}

func rgbOf(hex string) (rgb [3]float64, ok bool) {
	c, err := parseHex(hex)
	return c, err == nil
}

// terminalBackground is the background colour the terminal reported when it
// was asked whether it is dark, as a hex colour, or "". It is the answer
// kept from that one question: nothing is asked again.
func terminalBackground() string {
	if c, ok := lipgloss.DefaultRenderer().Output().BackgroundColor().(termenv.RGBColor); ok {
		return string(c)
	}
	return ""
}

// on draws a finished line on a surface, width columns of it. The line's own
// styles end in resets, which would end the surface too, so it is taken up
// again after each.
func on(surface lipgloss.AdaptiveColor, line string, width int) string {
	hex := surface.Light
	if lipgloss.HasDarkBackground() {
		hex = surface.Dark
	}
	if hex == "" || lipgloss.ColorProfile() == termenv.Ascii {
		return line
	}
	bg := "\x1b[" + lipgloss.ColorProfile().Color(hex).Sequence(true) + "m"
	line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[m")
	line = strings.ReplaceAll(line, "\x1b[m", "\x1b[m"+bg)
	return bg + line + strings.Repeat(" ", max(width-ansi.StringWidth(line), 0)) + "\x1b[m"
}

func onLines(surface lipgloss.AdaptiveColor, text string, width int) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = on(surface, l, width)
	}
	return strings.Join(lines, "\n")
}
