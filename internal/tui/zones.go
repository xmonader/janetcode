package tui

import (
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Clicking the interface's own choices: an approval prompt's keys, the
// rows of the command menu, of a picker, a dialog's list, a question's
// options. Each of those views marks where its clickable parts start
// with an invisible zone mark, an APC string carrying the zone's name,
// and a click renders the frame and reads which zone the pointer is in.
// The hit test is then the layout the user is looking at, whatever
// header, plan strip, notice rows or centring put the thing where it is;
// working the rows out a second time from the layout code went stale the
// moment a view gained a line.
//
// The marks never reach the terminal: View puts the frame through
// textfmt.StripUnsafeANSI, which drops every APC string, and they have
// no width, so nothing that measures or wraps a line notices them. They
// carry linkNonce, so text the model wrote cannot make one.

// zoneMark starts zone id on the line it is written into; the zone runs
// to the next mark or the end of the line. An empty id ends a zone.
func zoneMark(id string) string { return "\x1b_jcz" + linkNonce + ":" + id + "\x1b\\" }

// zoneInLine is the zone at display column x of a rendered line, "" for
// none.
func zoneInLine(line string, x int) string {
	head := "\x1b_jcz" + linkNonce + ":"
	zone, col := "", 0
	state := byte(ansi.NormalState)
	for i := 0; i < len(line); {
		seq, w, n, st := ansi.DecodeSequence(line[i:], state, nil)
		state = st
		if n <= 0 {
			break
		}
		switch {
		case w == 0 && strings.HasPrefix(seq, head) && strings.HasSuffix(seq, "\x1b\\"):
			zone = seq[len(head) : len(seq)-2]
		case w > 0:
			if x >= col && x < col+w {
				return zone
			}
			col += w
		}
		i += n
	}
	return ""
}

// zoneAt is the zone under screen cell (x, y) of the frame as it is drawn
// now.
func (m *model) zoneAt(x, y int) string {
	if !m.ready || m.quitting {
		return ""
	}
	lines := strings.Split(m.view(), "\n")
	if y < 0 || y >= len(lines) {
		return ""
	}
	return zoneInLine(lines[y], x)
}

// mouseZone takes a left press on a zone, reporting whether it used it.
// A press on the transcript is left to the selection and click-to-fold,
// which own it; the zones are all outside it or over it in a dialog.
func (m *model) mouseZone(msg tea.MouseMsg) (tea.Cmd, bool) {
	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft {
		return nil, false
	}
	if _, on := m.transcriptCell(msg.X, msg.Y, false); on {
		return nil, false
	}
	kind, arg, _ := strings.Cut(m.zoneAt(msg.X, msg.Y), ":")
	n, err := strconv.Atoi(arg)
	switch {
	case kind == "perm":
		return m.clickPermission(arg), true
	case err != nil:
		return nil, false
	case kind == "menu":
		return m.clickMenuRow(n), true
	case kind == "row":
		return m.clickListRow(n), true
	case kind == "ask":
		m.clickAskOption(n)
		return nil, true
	}
	return nil, false
}

// clickGuard is how long after an approval prompt appears a click on it
// is not taken as an answer: the prompt comes up under a pointer that may
// be on its way somewhere else, and a click meant for the composer must
// not grant a tool the session.
const clickGuard = 400 * time.Millisecond

// clickPermission answers the approval prompt as the key would.
func (m *model) clickPermission(key string) tea.Cmd {
	if m.mode() != modeApprove || len(key) != 1 {
		return nil
	}
	if time.Since(m.pending.shownAt) < clickGuard {
		m.status = "the prompt has just appeared · click again to answer it"
		m.refresh(false)
		return nil
	}
	m.pending.typedAt = time.Time{} // a click is not typing
	cmd, _ := m.handlePendingKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	return cmd
}

// clickMenuRow highlights a row of the command or @path menu; a click on
// the highlighted row takes it, as tab does, and a command that needs
// nothing more runs, as enter would.
func (m *model) clickMenuRow(i int) tea.Cmd {
	if m.mode() != modePrompt {
		return nil
	}
	c, idx := m.menu()
	if i < 0 || i >= len(c) {
		return nil
	}
	if i != idx {
		m.comp.move(m.input.Value(), len(c), i-idx, idx)
		m.layout()
		m.refresh(false)
		return nil
	}
	if cmd := c[i]; !m.comp.args && !cmd.guess && cmd.args == "" && strings.HasPrefix(cmd.name, "/") {
		m.input.Reset()
		m.layout()
		m.hist.remember(cmd.name)
		return m.command(cmd.name)
	}
	m.completeAt(true)
	m.layout()
	m.refresh(false)
	return nil
}

// clickListRow highlights row i of the dialog's list, and a click on the
// row already highlighted chooses it as enter does.
func (m *model) clickListRow(i int) tea.Cmd {
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	mode := m.mode()
	if i < 0 {
		return nil
	}
	var cur, n int
	var set func()
	switch mode {
	case modePicker:
		p := m.picker
		rows, idx := m.pickerRows()
		cur, n = idx, len(rows)
		set = func() { p.idx, p.idxFor = i, p.field.Value(); m.pickerPreview() }
	case modeConnect:
		c := m.connect
		rows, idx := m.visible()
		cur, n = idx, len(rows)
		set = func() { c.idx, c.idxFor = i, c.field.Value() }
	case modeWizard:
		w := m.wiz
		rows, idx := m.wizardRows()
		cur, n = idx, len(rows)
		set = func() { w.idx, w.idxFor = i, w.field.Value() }
	case modeOverlay:
		if m.ov.child != "" {
			return nil
		}
		switch m.ov.kind {
		case overlayAgents:
			n = len(m.overlayKids())
		case overlayJobs:
			n = len(m.overlayJobList())
		case overlayQueue:
			n = len(m.turn.queued)
		default:
			return nil
		}
		cur = m.ov.idx
		set = func() { m.ov.idx = i }
	default:
		return nil
	}
	if i >= n {
		return nil
	}
	if i == cur {
		cmd, _ := modeKeys[mode](m, enter)
		return cmd
	}
	set()
	m.refresh(false)
	return nil
}

// clickAskOption highlights an option of the question; a click on the
// highlighted one picks it.
func (m *model) clickAskOption(i int) {
	s := m.asking
	if s == nil || s.othering || i < 0 || i >= len(s.options()) {
		return
	}
	if i == s.opt {
		m.pickAskOption(i)
		return
	}
	s.opt = i
	m.refresh(false)
}
