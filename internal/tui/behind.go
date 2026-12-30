package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// A centred dialog used to blank the screen around it, and the reader lost
// their place: what the dialog is being asked about was gone. The window
// as it was stays behind it, in one quiet colour. It is composed here,
// once, from the dialog's finished body, so no dialog knows about it.

// behindDialog puts the screen behind a centred box. A body that is not one
// (a full-width view) is returned as it is, and so is every body where a
// quiet colour cannot be drawn: text as bright as the dialog's own would
// drown it.
func (m *model) behindDialog(body string) string {
	if m.opts.Plain || lipgloss.ColorProfile() == termenv.Ascii {
		return body
	}
	rows := strings.Split(body, "\n")
	if !isBox(rows) {
		return body
	}
	back := m.screenBehind(len(rows))
	paint := m.quietly
	for i, row := range rows {
		text := strings.TrimRight(ansi.Strip(row), " ")
		if text == "" {
			rows[i] = paint(back[i])
			continue
		}
		// A column of air on each side keeps the box off the text behind.
		from := len(text) - len(strings.TrimLeft(text, " "))
		to := ansi.StringWidth(text)
		left := ansi.Truncate(back[i], max(from-1, 0), "")
		left += strings.Repeat(" ", max(from-ansi.StringWidth(left), 0))
		room := max(m.width-to-1, 0)
		right := ""
		if room > 0 {
			right = ansi.Truncate(ansi.TruncateLeft(back[i], to+1, ""), room, "")
			right = " " + strings.Repeat(" ", max(room-ansi.StringWidth(right), 0)) + right
		}
		// The empty zone ends the box's last one, so a click on the text
		// behind does nothing.
		rows[i] = paint(left) + on(m.styles.surf.dialog, ansi.Cut(row, from, to), to-from) + zoneMark("") + paint(right)
	}
	return strings.Join(rows, "\n")
}

// quietly draws text that is behind something: one faint colour, line by line.
func (m *model) quietly(s string) string {
	c := m.styles.surf.behind
	if c.Dark == "" {
		c = m.styles.col.border
	}
	quiet := lipgloss.NewStyle().Foreground(c)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l = ansi.Strip(l); strings.TrimSpace(l) != "" {
			l = quiet.Render(l)
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// isBox reports whether the drawn part of rows is one bordered box.
func isBox(rows []string) bool {
	first, last := "", ""
	for _, r := range rows {
		if t := strings.TrimSpace(ansi.Strip(r)); t != "" {
			if first == "" {
				first = t
			}
			last = t
		}
	}
	return strings.HasPrefix(first, "╭") && strings.HasSuffix(last, "╯")
}

// screenBehind is the n rows between header and status line as they are
// without a dialog, unstyled. It takes only the transcript lines in view,
// so a key in a dialog costs the same however long the session is.
func (m *model) screenBehind(n int) []string {
	var rows []string
	if p := m.planView(); p != "" {
		rows = strings.Split(p, "\n")
	}
	v := &m.viewport
	top := min(max(v.YOffset, 0), len(v.lines))
	rows = append(rows, v.lines[top:min(top+v.Height, len(v.lines))]...)
	for i := len(v.lines) - top; i < v.Height; i++ {
		rows = append(rows, "")
	}
	rows = append(rows, strings.Split(m.footerView(), "\n")...)
	out := make([]string, n)
	for i := range out {
		if i < len(rows) {
			out[i] = ansi.Truncate(ansi.Strip(rows[i]), m.width, "")
		}
	}
	return out
}
