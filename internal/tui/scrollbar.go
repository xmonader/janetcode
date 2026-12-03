package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// The transcript's scrollbar: one column at the right edge, drawn only
// while the text is longer than the window, and never in plain mode or on
// a terminal too narrow to spare the column. A press on the track pages
// toward it, a press on the thumb grabs it, and dragging moves the view in
// proportion. The text is wrapped one column narrower while the bar is
// there, so nothing runs under it.

// scrollbarMinWidth is the narrowest terminal that gets a scrollbar.
const scrollbarMinWidth = 40

// barCols is the columns the scrollbar takes from the text.
func (s *scroller) barCols() int {
	if s.barOn {
		return 1
	}
	return 0
}

// thumb is the thumb's first row and height within the track, which is
// as tall as the window.
func (s *scroller) thumb() (top, size int) {
	h, total := s.Height, len(s.lines)
	if h < 1 || total <= h {
		return 0, h
	}
	size = max(1, h*h/total)
	if maxY := s.maxYOffset(); maxY > 0 {
		top = s.YOffset * (h - size) / maxY
	}
	return top, size
}

// offsetForThumbTop is the scroll offset that puts the thumb's first row
// at row (rounded to the nearest, so both ends are reachable exactly).
func (s *scroller) offsetForThumbTop(row int) int {
	_, size := s.thumb()
	room := s.Height - size
	if room <= 0 {
		return 0
	}
	row = min(max(row, 0), room)
	maxY := s.maxYOffset()
	return (row*maxY + room/2) / room
}

// barWanted reports whether a transcript of n lines should show the bar.
func (m *model) barWanted(n int) bool {
	return !m.opts.Plain && m.width >= scrollbarMinWidth && n > m.viewport.Height
}

// setBar shows or hides the bar, with the glyphs of the current theme.
func (m *model) setBar(on bool) {
	m.viewport.barOn = on
	m.viewport.barThumb = m.styles.accent.Render("┃")
	m.viewport.barTrack = m.styles.faint.Render("│")
	if !on {
		m.barDrag = barDrag{}
	}
}

// barDrag is a grab of the thumb in progress: the row within the thumb the
// pointer took it by.
type barDrag struct {
	on   bool
	grab int
}

// mouseBar handles the left button over the scrollbar column, reporting
// whether it used the event. A drag that began on the bar keeps hold of it
// wherever the pointer goes, as scrollbars do.
func (m *model) mouseBar(msg tea.MouseMsg) (tea.Cmd, bool) {
	if !m.ready || !m.viewport.barOn || m.mode().modal() {
		return nil, false
	}
	row := msg.Y - 1 - m.planHeight()
	switch {
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
		if msg.X != m.viewport.Width-1 || row < 0 || row >= m.viewport.Height {
			return nil, false
		}
		m.drag = drag{}
		m.viewport.clearSelection()
		top, size := m.viewport.thumb()
		switch {
		case row < top:
			m.viewport.scrollUp(m.viewport.Height)
		case row >= top+size:
			m.viewport.scrollDown(m.viewport.Height)
		default:
			m.barDrag = barDrag{on: true, grab: row - top}
		}
		cmd := m.syncPinned()
		m.refresh(false)
		return cmd, true
	case msg.Action == tea.MouseActionMotion && m.barDrag.on:
		m.viewport.SetYOffset(m.viewport.offsetForThumbTop(row - m.barDrag.grab))
		cmd := m.syncPinned()
		m.refresh(false)
		return cmd, true
	case msg.Action == tea.MouseActionRelease && m.barDrag.on:
		m.barDrag = barDrag{}
		return nil, true
	}
	return nil, false
}
