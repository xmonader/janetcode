package tui

import (
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
)

// The command palette: every key action and every slash command in one
// list you filter by typing, so a feature is found by what it is called
// rather than by remembering which key or command it lives on. It is the
// same picker /resume and /model use; this file only builds its rows and
// says what enter does with one.

const (
	paletteKeys     = "keys"
	paletteCommands = "commands"
)

// keyPalette is alt+p (action palette).
func (m *model) keyPalette(tea.KeyMsg) (tea.Cmd, bool) {
	return m.openPalette(), true
}

// paletteSkips are the actions the palette does not offer: itself, and
// the keys that act on the composer's draft (sending it, cancelling it,
// completing or replacing it from history). Run from the palette they
// sent or discarded a draft the palette promises to leave alone.
var paletteSkips = map[keymap.Action]bool{
	keymap.Submit: true, keymap.Newline: true, keymap.Cancel: true, keymap.Interrupt: true,
	keymap.Complete: true, keymap.HistoryPrev: true, keymap.HistoryNext: true,
}

// openPalette puts the palette up over the transcript. The composer's
// draft is left alone: choosing a row runs it without touching what was
// being typed, except for a command that needs an argument, which is
// started in the composer for you to finish.
func (m *model) openPalette() tea.Cmd {
	var rows []row
	for _, d := range keymap.Defs {
		if d.Action == keymap.Palette || paletteSkips[d.Action] {
			continue
		}
		binding := m.keys.Label(d.Action)
		rows = append(rows, row{
			section: "Keys",
			key:     string(d.Action) + " " + binding,
			cells:   []string{string(d.Action), binding, d.Help},
			name:    paletteKeys + ":" + string(d.Action),
		})
	}
	for _, c := range m.allCommands() {
		rows = append(rows, row{
			section: "Commands",
			key:     c.name + " " + c.args,
			cells:   []string{c.name, c.args, m.commandDesc(c, false)},
			name:    paletteCommands + ":" + c.name,
		})
	}
	return m.openPicker(&picker{
		title:  "Command palette",
		hint:   "type to filter keys and commands · enter runs it",
		rows:   rows,
		filter: paletteFilter,
		choose: func(r row, _ string) tea.Cmd { return m.runPaletteRow(r.name) },
	})
}

// paletteFilter keeps the rows every word of the query matches. A word
// matches a row's name and binding by its letters in order, like the
// command menu does, so "rsm" finds /resume; the description is searched
// only for the word as written, since letters in order would match
// nearly any sentence.
func paletteFilter(rows []row, query string) []row {
	words := strings.Fields(strings.ToLower(query))
	var out []row
	for _, r := range rows {
		head := strings.ToLower(r.key)
		desc := ""
		if n := len(r.cells); n > 0 {
			desc = strings.ToLower(r.cells[n-1])
		}
		ok := true
		for _, w := range words {
			if !fuzzyMatch(head, w) && !strings.Contains(desc, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}

// runPaletteRow does what pressing the key or typing the command would
// have done. A key action goes through the same handler table the
// keyboard uses; a command goes through m.command, as enter does for the
// composer's text, unless it has a required argument: then it is started
// in the composer, as the command menu does, because running it bare
// would only print its usage.
func (m *model) runPaletteRow(name string) tea.Cmd {
	kind, id, _ := strings.Cut(name, ":")
	switch kind {
	case paletteKeys:
		act, ok := actionKeys[keymap.Action(id)]
		if !ok {
			return nil
		}
		msg := tea.KeyMsg{}
		if k := m.keys.First(keymap.Action(id)); k != "" {
			msg = keyMsgFor(k)
		}
		cmd, handled := act(m, msg)
		if !handled {
			// The key falls through to the composer in this state (page_up
			// with text typed, history_prev with no menu): nothing to run.
			m.note(id + " has nothing to do right now")
			m.refresh(false)
		}
		return cmd
	case paletteCommands:
		for _, c := range m.allCommands() {
			if c.name != id {
				continue
			}
			if strings.Contains(c.args, "<") {
				m.input.SetValue(c.name + " ")
				m.input.CursorEnd()
				m.layout()
				m.refresh(false)
				return nil
			}
			return m.command(c.name)
		}
	}
	return nil
}

// keyMsgFor builds the key press a binding spells ("ctrl+r", "alt+e",
// "shift+tab", "ctrl+x ctrl+e" -> its last key), for the handlers that
// read the key's name, such as ctrl+c's "again to quit" line.
func keyMsgFor(spec string) tea.KeyMsg {
	if i := strings.LastIndex(spec, " "); i >= 0 {
		spec = spec[i+1:]
	}
	alt := false
	if rest, ok := strings.CutPrefix(spec, "alt+"); ok {
		spec, alt = rest, true
	}
	if utf8.RuneCountInString(spec) == 1 {
		r, _ := utf8.DecodeRuneInString(spec)
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: alt}
	}
	for t := tea.KeyType(-200); t < 256; t++ {
		if t.String() == spec {
			return tea.KeyMsg{Type: t, Alt: alt}
		}
	}
	return tea.KeyMsg{}
}

// The palette runs rows through actionKeys, so listing it in actionKeys'
// own initializer would be an initialization cycle.
func init() { actionKeys[keymap.Palette] = (*model).keyPalette }
