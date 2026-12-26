package tui

import (
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// Undo and redo in the prompt box. The composer is changed from many
// places (typing, pastes, history recall, completion, clearing, vim), so
// rather than each saving its own step, the text is compared once after
// every message (noteEdit). Paste chips are text like any other, and what
// they stand for is kept for the whole session, so undoing brings a chip
// back whole. Vim's u keeps its own stack: its steps are vim's changes.

const (
	// editSteps and editBytes bound what is kept; a prompt is not a
	// novel, but one written in $EDITOR can be long.
	editSteps = 200
	editBytes = 1 << 20
	// editPause ends a run of typing: what comes after it is a new step.
	editPause = time.Second
)

type editKind int

const (
	editOther   editKind = iota // a paste, a recall, a cut: always its own step
	editTyping                  // characters typed
	editErasing                 // one character deleted
)

type promptEdits struct {
	past, future []vimSnap
	// last is the composer as the latest message left it: the state an
	// edit made by the next one is undone to.
	last vimSnap
	// kind, end, char and at describe the latest edit, for grouping.
	kind editKind
	end  int
	char rune
	at   time.Time
	// depth is how deep Update is in itself; only the outermost looks.
	depth int
}

// reset forgets every step: the prompt was sent.
func (e *promptEdits) reset() { *e = promptEdits{depth: e.depth} }

// noteEdit records what the message just handled did to the composer.
// Dialogs borrow the composer (a denial reason, a secret), so nothing is
// looked at while one is up.
func (m *model) noteEdit(msg tea.Msg) {
	e := &m.edits
	if e.depth--; e.depth > 0 || m.mode() != modePrompt {
		return
	}
	key, isKey := msg.(tea.KeyMsg)
	text := m.input.Value()
	if text == e.last.text {
		if isKey {
			// Moving the cursor ends a run: typing elsewhere is a new step.
			if _, pos := m.vimText(); pos != e.last.pos {
				e.last.pos, e.kind = pos, editOther
			}
		}
		return
	}
	_, pos := m.vimText()
	// Fast typing, or a slow link, brings several characters in one key
	// message: that is typing all the same.
	typed := isKey && !key.Paste && !m.vim.normal && (key.Type == tea.KeyRunes || key.Type == tea.KeySpace)
	e.record(vimSnap{text, pos}, typed, time.Now())
}

// record moves last to now, saving a step unless the change carries on
// the run of typing or deleting before it.
func (e *promptEdits) record(now vimSnap, typed bool, at time.Time) {
	old, cur := []rune(e.last.text), []rune(now.text)
	p := 0
	for p < len(old) && p < len(cur) && old[p] == cur[p] {
		p++
	}
	s := 0
	for s < len(old)-p && s < len(cur)-p && old[len(old)-1-s] == cur[len(cur)-1-s] {
		s++
	}
	removed, added := old[p:len(old)-s], cur[p:len(cur)-s]
	kind, end, char := editOther, 0, rune(0)
	switch {
	case typed && len(removed) == 0 && len(added) > 0:
		kind, end, char = editTyping, p+len(added), added[len(added)-1]
	case len(added) == 0 && len(removed) == 1:
		kind, end, char = editErasing, p, removed[0]
	}
	joins := kind != editOther && kind == e.kind && at.Sub(e.at) < editPause
	switch {
	case !joins:
	case kind == editTyping:
		// A word and the space after it are one step.
		joins = p == e.end && (unicode.IsSpace(added[0]) || !unicode.IsSpace(e.char))
	default:
		// Backspace ends where the last one began, delete where it did.
		joins = (p+1 == e.end || p == e.end) && (!unicode.IsSpace(char) || unicode.IsSpace(e.char))
	}
	if !joins {
		e.past = trimEdits(append(e.past, e.last))
	}
	e.future = nil
	e.last, e.kind, e.end, e.char, e.at = now, kind, end, char, at
}

// trimEdits drops the oldest steps past the bounds, keeping the newest.
func trimEdits(steps []vimSnap) []vimSnap {
	size, from := 0, len(steps)
	for from > 0 && len(steps)-from < editSteps {
		size += len(steps[from-1].text)
		if size > editBytes && from < len(steps) {
			break
		}
		from--
	}
	return steps[from:]
}

// keyUndoInput is ctrl+_ (what a terminal sends for ctrl+- and ctrl+/).
func (m *model) keyUndoInput(tea.KeyMsg) (tea.Cmd, bool) {
	m.stepEdit(&m.edits.past, &m.edits.future, "nothing to undo in the prompt")
	return nil, true
}

func (m *model) keyRedoInput(tea.KeyMsg) (tea.Cmd, bool) {
	m.stepEdit(&m.edits.future, &m.edits.past, "nothing to redo in the prompt")
	return nil, true
}

// stepEdit takes the newest state off from, puts the one on screen on to,
// and shows the former.
func (m *model) stepEdit(from, to *[]vimSnap, empty string) {
	n := len(*from)
	if n == 0 {
		m.notice.flash(empty)
		m.refresh(false)
		return
	}
	s := (*from)[n-1]
	*from = (*from)[:n-1]
	_, pos := m.vimText()
	*to = append(*to, vimSnap{m.input.Value(), pos})
	recalled := m.recalling()
	m.input.SetValue(s.text)
	m.vimMoveTo(s.pos)
	m.vimClamp()
	// Undoing a recall leaves the history: the next ↑ must not keep this
	// text as an edit of the entry it took back.
	if recalled && !m.recalling() {
		m.hist.leave()
	}
	m.edits.last, m.edits.kind = s, editOther
	// A cleared draft that is back needs no "↑ brings it back".
	if s.text != "" && s.text == m.hist.cleared {
		m.hist.cleared, m.status = "", ""
	}
	m.layout()
	m.refresh(false)
}
