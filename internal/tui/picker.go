package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/textfmt"
)

// The /connect dialog had the only searchable list in the interface;
// every other list — sessions, models — was a numbered printout and a
// typed number. The list machinery (matchRows, renderRows, the dialog
// box) is now shared, and picker is the thin wrapper that turns it into a
// modal over the transcript: a search field, a highlighted row, and a
// function to call with whatever was chosen.
//
// Typed arguments keep working: /resume 3 and /resume <id> never open the
// picker, and the picker is only what you get when you ask for the list.
type picker struct {
	title  string
	hint   string // a line under the title saying what the list is for
	rows   []row
	field  textinput.Model
	idx    int
	idxFor string
	// winRows is the list budget the last frame fitted, so pgup and
	// pgdown move by a screenful of the window actually drawn.
	winRows int
	// choose is called with the highlighted row, or with a zero row and
	// the typed text when nothing matches and free text is allowed.
	choose func(r row, typed string) tea.Cmd
	// preview is called as the highlight moves, so a picker can try a
	// choice live before enter keeps it. cancel restores whatever was
	// in force when the picker opened; it is not called after choose.
	preview func(r row)
	cancel  func()
	// filter replaces the plain word match when the list is more than a
	// flat list: the session picker keeps a match's parents so a fork is
	// never shown adrift from what it branched off (see
	// session.FilterLineage).
	filter func(rows []row, query string) []row
	// layout, when set, rewrites the matching rows' cells to fit the
	// width they are about to be drawn at.
	layout func(rows []row, inner int) []row
	// freeText allows enter with no match, handing over the typed text.
	freeText bool
	// search is called once, the first time anything is typed, so a
	// picker that searches more than its rows show (the session picker
	// looks in what was said) loads that only when someone searches,
	// rather than on every open or every keystroke.
	search   func()
	searched bool
	// detail is a line under the rows about the highlighted one: the
	// session picker shows the stretch of conversation a search matched.
	detail func(r row) string
	// rename, when set, lets ctrl+r retitle the highlighted row without
	// leaving the list: titleOf is what the field starts with, and rename
	// stores the new title or says why it could not.
	rename  func(r row, title string) error
	titleOf func(r row) string
	// remove, when set, lets ctrl+d delete the highlighted row after a y/n
	// confirm. refuse, required with it, says why a row cannot go ("" when
	// it can), and is asked first, so a refusal never comes after the
	// person said yes.
	remove func(r row) error
	refuse func(r row) string
	// mode is what the keyboard is doing: browsing the list, typing a new
	// name for target into edit, or confirming target's deletion.
	mode   pickerMode
	edit   textinput.Model
	target row
	// note is the outcome of the last rename or delete, shown on the status line
	// until the next key.
	note string
}

type pickerMode int

const (
	pickerBrowse pickerMode = iota
	pickerRenaming
	pickerConfirming
)

// hasStatus is whether the picker draws a status line under its rows:
// for a detail, or for the rename field, the delete question and their
// outcomes.
func (p *picker) hasStatus() bool { return p.detail != nil || p.rename != nil || p.remove != nil }

// pickerMinWidth is the narrowest the picker box is drawn; a narrower
// terminal clips it rather than crashing.
const pickerMinWidth = 16

// openPicker shows a searchable list over the transcript.
func (m *model) openPicker(p *picker) tea.Cmd {
	p.field = textinput.New()
	p.field.Prompt = ""
	p.field.Focus()
	m.picker = p
	m.input.Blur()
	m.refresh(false)
	return textinput.Blink
}

func (m *model) closePicker() {
	m.picker = nil
	m.input.Focus()
	m.refresh(false)
}

// pickerRows are the rows matching the search field, and the highlight.
func (m *model) pickerRows() ([]row, int) {
	p := m.picker
	match := matchRows
	if p.filter != nil {
		match = p.filter
	}
	out := match(p.rows, p.field.Value())
	if v := p.field.Value(); v != p.idxFor {
		p.idxFor, p.idx = v, 0
	}
	if p.idx >= len(out) {
		p.idx = max(len(out)-1, 0)
	}
	return out, p.idx
}

// handlePickerKey drives the modal; every key is consumed.
func (m *model) handlePickerKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	p := m.picker
	switch p.mode {
	case pickerRenaming:
		return m.pickerRenameKey(msg), true
	case pickerConfirming:
		m.pickerConfirmKey(msg)
		return nil, true
	}
	p.note = ""
	switch keyName(msg) {
	case "ctrl+d":
		// Without a remove hook ctrl+d stays the field's delete-forward.
		if p.remove == nil {
			break
		}
		if rows, idx := m.pickerRows(); len(rows) > 0 {
			r := rows[idx]
			if why := p.refuse(r); why != "" {
				p.note = why
			} else {
				p.target, p.mode = r, pickerConfirming
			}
		}
		m.refresh(false)
		return nil, true
	case "ctrl+r":
		if p.rename == nil {
			break
		}
		if rows, idx := m.pickerRows(); len(rows) > 0 {
			p.target, p.mode = rows[idx], pickerRenaming
			p.edit = textinput.New()
			p.edit.Prompt = ""
			p.edit.CharLimit = 200
			if p.titleOf != nil {
				p.edit.SetValue(p.titleOf(p.target))
			}
			p.edit.CursorEnd()
			p.field.Blur()
			p.edit.Focus()
		}
		m.refresh(false)
		return textinput.Blink, true
	case "esc", "ctrl+c":
		cancel := p.cancel
		m.closePicker()
		if cancel != nil {
			cancel()
		}
		return nil, true
	case "enter":
		rows, idx := m.pickerRows()
		typed := strings.TrimSpace(p.field.Value())
		choose := p.choose
		switch {
		case len(rows) > 0:
			r := rows[idx]
			m.closePicker()
			return choose(r, typed), true
		case p.freeText && typed != "":
			m.closePicker()
			return choose(row{}, typed), true
		}
		return nil, true
	}
	if rows, idx := m.pickerRows(); len(rows) > 0 {
		if next, ok := listMove(keyName(msg), idx, len(rows), m.dialogStep(p.winRows)); ok {
			p.idx, p.idxFor = next, p.field.Value()
			m.pickerPreview()
			m.refresh(false)
			return nil, true
		}
	}
	var cmd tea.Cmd
	p.field, cmd = p.field.Update(msg)
	if p.search != nil && !p.searched && strings.TrimSpace(p.field.Value()) != "" {
		p.searched = true
		p.search()
	}
	m.pickerPreview()
	m.refresh(false)
	return cmd, true
}

// pickerRenameKey drives the rename field: enter stores the title, esc
// leaves the old one, anything else edits it.
func (m *model) pickerRenameKey(msg tea.KeyMsg) tea.Cmd {
	p := m.picker
	switch keyName(msg) {
	case "esc", "ctrl+c":
		p.note = "rename cancelled"
	case "enter":
		// Control characters would reach the terminal every time the
		// title is drawn; a pasted newline is already a space here.
		title := strings.TrimSpace(sanitize(p.edit.Value()))
		if title == "" {
			p.note = "a title cannot be empty; kept the old one"
		} else if err := p.rename(p.target, title); err != nil {
			p.note = "rename failed: " + err.Error()
		} else {
			p.note = "renamed to " + textfmt.Clip(title, 40)
		}
	default:
		var cmd tea.Cmd
		p.edit, cmd = p.edit.Update(msg)
		m.refresh(false)
		return cmd
	}
	p.mode = pickerBrowse
	p.edit.Blur()
	p.field.Focus()
	m.refresh(false)
	return nil
}

// pickerConfirmKey answers the delete question: y deletes, any other key
// (esc included) keeps the row.
func (m *model) pickerConfirmKey(msg tea.KeyMsg) {
	p := m.picker
	p.mode = pickerBrowse
	name := rowName(p.target)
	if k := keyName(msg); k != "y" && k != "Y" {
		p.note = "kept " + name
	} else if err := p.remove(p.target); err != nil {
		p.note = "delete failed: " + err.Error()
	} else {
		p.note = "deleted " + name
	}
	m.refresh(false)
}

// rowName is how a row is named in a note: its last cell (the label),
// clipped, without the indent a lineage gives it.
func rowName(r row) string {
	if len(r.cells) == 0 {
		return r.name
	}
	name := strings.TrimLeft(r.cells[len(r.cells)-1], " └…")
	return textfmt.Clip(name, 40)
}

// pickerPreview tells the picker about the highlighted row, if it asked.
func (m *model) pickerPreview() {
	p := m.picker
	if p == nil || p.preview == nil {
		return
	}
	rows, idx := m.pickerRows()
	if len(rows) == 0 {
		return
	}
	p.preview(rows[idx])
}

// pickerView draws the modal, in the same box the connect dialog uses.
func (m *model) pickerView(height int) string {
	p := m.picker
	// Never narrower than pickerMinWidth: on a terminal a few columns
	// wide the box's inner width went negative and the rule under the
	// search field panicked in strings.Repeat.
	w := max(min(dialogWidth, m.width-4), pickerMinWidth)
	inner := w - 4
	p.field.Width = inner - 3
	var lines []string
	add := func(s string) { lines = append(lines, truncateLine(s, inner)) }
	add(m.styles.key.Render(p.title))
	if p.hint != "" {
		add(m.styles.dim.Render(p.hint))
	}
	add("")
	add(m.styles.accent.Render("› ") + p.field.View())
	add(m.styles.faint.Render(strings.Repeat("─", inner)))
	rows, idx := m.pickerRows()
	if len(rows) == 0 {
		add("  " + m.styles.dim.Render("nothing matches"))
	} else {
		// What follows the rows: their "n of N" line, a blank, the key
		// help and the two border rows -- plus, for the theme picker, a
		// blank and the swatch. Leaving the swatch out clipped the key
		// help and the bottom border off an 80x24 terminal.
		chrome := len(lines) + 5
		if p.preview != nil {
			chrome += 1 + strings.Count(m.themeSwatch(), "\n") + 1
		}
		if p.hasStatus() {
			chrome++
		}
		budget := fitRows(height, chrome)
		p.winRows = budget
		shown := rows
		if p.layout != nil {
			shown = p.layout(rows, inner)
		}
		lines = append(lines, renderRows(m.styles, shown, idx, inner, budget)...)
	}
	// The detail line is always drawn when the picker has one, blank or
	// not, so the box does not jump a line as the highlight moves. With
	// nothing matching it is asked about the zero row, so it can still
	// say a search is not finished.
	if p.hasStatus() {
		add("  " + m.pickerStatus(rows, idx, inner-2))
	}
	if p.preview != nil && len(rows) > 0 {
		add("")
		add(m.themeSwatch())
	}
	add("")
	help := "↑↓ move · enter select · esc close"
	switch {
	case p.mode == pickerRenaming:
		help = "enter saves the title · esc keeps the old one"
	case p.mode == pickerConfirming:
		help = "y deletes it · any other key keeps it"
	case p.rename != nil || p.remove != nil:
		help = "↑↓ move · enter select"
		if p.rename != nil {
			help += " · ctrl+r rename"
		}
		if p.remove != nil {
			help += " · ctrl+d delete"
		}
		help += " · esc close"
	}
	if p.preview != nil {
		help = "↑↓ preview · enter keep · esc restore"
	}
	if len(rows) == 0 && p.freeText && strings.TrimSpace(p.field.Value()) != "" {
		help = "enter uses what you typed · esc close"
	}
	add(m.styles.faint.Render(help))
	box := m.styles.dialog.Width(w - 2).Render(strings.Join(lines, "\n"))
	return clipHeight(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, box), height)
}

// pickerStatus is the line under the rows: the rename field while one is
// typed, the delete question, the outcome of the last rename, or else the detail of the
// highlighted row (the zero row when nothing matches, so a picker can
// still say a search is not finished).
func (m *model) pickerStatus(rows []row, idx, width int) string {
	p := m.picker
	switch {
	case p.mode == pickerRenaming:
		label := "new title › "
		p.edit.Width = max(width-lipgloss.Width(label)-1, 1)
		return m.styles.accent.Render(label) + p.edit.View()
	case p.mode == pickerConfirming:
		return m.styles.accent.Render("delete " + rowName(p.target) + "? y/n")
	case p.note != "":
		return m.styles.key.Render(p.note)
	case p.detail != nil:
		var r row
		if len(rows) > 0 {
			r = rows[idx]
		}
		return m.styles.dim.Render(p.detail(r))
	}
	return ""
}
