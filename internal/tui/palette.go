package tui

import (
	"sort"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/keymap"
)

// The command palette: every key action and every slash command in one
// list you filter by typing, so a feature is found by what it is called
// rather than by remembering which key or command it lives on. With
// nothing typed it leads with what people come for, in plain words. It is
// the same picker /resume and /model use; this file only builds its rows
// and says what enter does with one.

const (
	paletteKeys     = "keys"
	paletteCommands = "commands"
	paletteRest     = "Everything else"
)

// paletteFirst are the rows the palette opens on, most useful first.
var paletteFirst = []struct{ name, label, desc string }{
	{"/model", "Choose a model", "which one answers you"},
	{"/resume", "Resume a conversation", "reopen an earlier one"},
	{"/clear", "New conversation", "start with a clean slate"},
	{"/undo", "Undo the last change", "put the files back"},
	{"/diff", "See the changes", "what differs from the last commit"},
	{"/plan", "Plan first", "change nothing until you approve"},
	{"/commit", "Commit", "save this session's work in git"},
	{"/settings", "Settings", "change them in a form"},
	{"/connect", "Connect a provider", "add an API key or sign in"},
	{"/help", "Help", "keys and commands"},
}

// paletteTwins are the actions that do what a command does, so the two
// make one row. The row runs the command, except where the key does more
// than the bare command (effort: bare /effort only reports).
var paletteTwins = map[keymap.Action]string{
	keymap.Agents: "/agents", keymap.Effort: "/effort", keymap.Find: "/find",
	keymap.Voice: "/voice", keymap.Quit: "/quit",
}

var paletteKeyRuns = map[keymap.Action]bool{keymap.Effort: true}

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
	return m.openPicker(&picker{
		title:  "Command palette",
		hint:   "type what you want to do · enter runs it",
		rows:   m.paletteRows(),
		filter: m.paletteFilter,
		layout: paletteLayout,
		choose: func(r row, _ string) tea.Cmd { return m.runPaletteRow(r.name) },
	})
}

// paletteRows are the palette's rows: cells are the label, a few words,
// and the key or command that does the same; key is the other names the
// row is found by.
func (m *model) paletteRows() []row {
	cmds := m.allCommands()
	byName := map[string]command{}
	for _, c := range cmds {
		byName[c.name] = c
	}
	twin := map[string]keymap.Action{}
	for a, name := range paletteTwins {
		twin[name] = a
	}
	// commandRow is a command's row, with its twin key folded in.
	commandRow := func(c command, label, desc, hint string) row {
		r := row{section: paletteRest, key: c.name, name: paletteCommands + ":" + c.name}
		if a, ok := twin[c.name]; ok {
			r.key += " " + string(a) + " " + m.keys.Label(a) + " " + keymap.Title(a)
			if paletteKeyRuns[a] {
				r.name = paletteKeys + ":" + string(a)
			}
			if label == c.name {
				label = keymap.Title(a)
			}
			hint = c.name
			if k := m.keys.First(a); k != "" {
				hint = k + " · " + c.name
			}
		}
		r.cells = []string{label, desc, hint}
		return r
	}

	var rows []row
	first := map[string]bool{}
	for _, f := range paletteFirst {
		c, ok := byName[f.name]
		if !ok {
			continue
		}
		first[f.name] = true
		r := commandRow(c, f.label, f.desc, f.name)
		r.section = ""
		// With no provider nothing else works until there is one.
		if f.name == "/connect" && m.opts.Agent.Settings().Provider == nil {
			rows = append([]row{r}, rows...)
			continue
		}
		rows = append(rows, r)
	}
	var quit []row
	sortEveryday(cmds)
	for _, c := range cmds {
		if first[c.name] {
			continue
		}
		desc := c.short
		if desc == "" {
			desc = m.commandDesc(c, false)
		}
		r := commandRow(c, c.name, desc, "")
		if c.name == "/quit" {
			quit = append(quit, r)
			continue
		}
		rows = append(rows, r)
	}
	for _, d := range keymap.Defs {
		if d.Action == keymap.Palette || paletteSkips[d.Action] {
			continue
		}
		if name, ok := paletteTwins[d.Action]; ok {
			if _, has := byName[name]; has {
				continue
			}
		}
		rows = append(rows, row{
			section: paletteRest,
			key:     string(d.Action) + " " + m.keys.Label(d.Action),
			cells:   []string{keymap.Title(d.Action), d.Help, m.keys.First(d.Action)},
			name:    paletteKeys + ":" + string(d.Action),
		})
	}
	return append(rows, quit...)
}

// paletteLayout fits a row's words and its key or command into what the
// label leaves, the key at the right edge. The words give way first.
func paletteLayout(rows []row, inner int) []row {
	label := 0
	for _, r := range rows {
		label = max(label, lipgloss.Width(r.cells[0]))
	}
	// As columnWidths caps the label column of two.
	label = min(label, (inner-4)/2)
	room := inner - 2 - label - 2
	out := make([]row, len(rows))
	for i, r := range rows {
		desc, hint := r.cells[1], r.cells[2]
		left := room - lipgloss.Width(hint) - 2
		if lipgloss.Width(desc) > left && left < 18 {
			desc = "" // a stub of a few words says nothing
		}
		if hint != "" && left >= 0 {
			desc = pad(desc, left) + "  " + hint
		} else if hint != "" {
			desc = strings.Repeat(" ", max(0, room-lipgloss.Width(hint))) + hint
		}
		r.cells = []string{r.cells[0], desc}
		out[i] = r
	}
	return out
}

// paletteFilter keeps the rows every word of the query matches, and those
// the query is about (meant, as the slash menu finds /lsp for "errors").
// A word matches a row's names by its letters in order, so "rsm" finds
// /resume; labels and descriptions are searched only for the word as
// written, since letters in order would match nearly any sentence.
func (m *model) paletteFilter(rows []row, query string) []row {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return rows
	}
	all := m.allCommands()
	about := func(typed string) map[string]bool {
		out := map[string]bool{}
		for _, c := range meant(all, nil, typed) {
			out[c.name] = true
		}
		return out
	}
	phrase := about(strings.Join(words, " "))
	byWord := make([]map[string]bool, len(words))
	for i, w := range words {
		byWord[i] = about(w)
	}
	type hit struct {
		r    row
		rank int
	}
	var hits []hit
	for _, r := range rows {
		cmd := paletteCommand(r)
		head := strings.ToLower(r.key)
		text := strings.ToLower(r.cells[0] + " " + r.cells[1])
		ok, related := true, 0
		for i, w := range words {
			switch {
			case fuzzyMatch(head, w) || strings.Contains(text, w):
			case byWord[i][cmd]:
			default:
				ok = false
			}
			if byWord[i][cmd] {
				related++
			}
		}
		if !ok && !phrase[cmd] {
			continue
		}
		rank := paletteRank(r, words)
		if rank > 3 && (phrase[cmd] || related == len(words)) {
			rank = 3
		}
		r.section = "" // one list, best first
		hits = append(hits, hit{r, rank})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })
	out := make([]row, len(hits))
	for i, h := range hits {
		out[i] = h.r
	}
	return out
}

// paletteCommand is the command a row stands for, "" for a key alone.
func paletteCommand(r row) string {
	kind, id, _ := strings.Cut(r.name, ":")
	if kind == paletteKeys {
		return paletteTwins[keymap.Action(id)]
	}
	return id
}

// paletteRank orders a row matched by the query: a name equal to it, then
// starting with it, then containing it, then the rest (4).
func paletteRank(r row, words []string) int {
	q := strings.TrimPrefix(strings.Join(words, " "), "/")
	_, id, _ := strings.Cut(r.name, ":")
	names := []string{id, paletteCommand(r), r.cells[0]}
	best := 4
	for _, n := range names {
		n = strings.TrimPrefix(strings.ToLower(n), "/")
		switch {
		case n == "":
		case n == q:
			return 0
		case strings.HasPrefix(n, q):
			best = min(best, 1)
		case strings.Contains(n, q):
			best = min(best, 2)
		}
	}
	return best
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
			m.note(keymap.Title(keymap.Action(id)) + ": nothing to do right now")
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
