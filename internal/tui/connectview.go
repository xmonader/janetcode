// Rendering the connect dialog: how much room it gets, the breadcrumb and
// context above the list, and laying the rows out in columns. What the
// dialog is for and what the keys do is in connect.go.
package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// fitRows is how many list lines a modal may draw when the body is
// height rows tall and chrome lines are spent on the title, the search
// field and the help line. A short terminal used to get the full
// twelve, which pushed the title and the search field off the top of
// the screen because lipgloss.Place centres what it is given.
// dialogStep is how far pgup and pgdown move in a modal list: the window
// the last frame actually fitted, never zero.
func (m *model) dialogStep(win int) int {
	if win < minDialogRows {
		return dialogRows
	}
	return win
}

// listMove is how the highlight moves in every modal list: up and down
// wrap around, pgup and pgdown move by the window the last frame drew.
// It reports whether the key was one of those, so the picker, /connect
// and the step dialog agree without saying it three times.
func listMove(key string, idx, n, step int) (next int, handled bool) {
	switch key {
	case "up", "ctrl+p":
		if n == 0 {
			return idx, true
		}
		return (idx - 1 + n) % n, true
	case "down", "ctrl+n":
		if n == 0 {
			return idx, true
		}
		return (idx + 1) % n, true
	case "pgup":
		return max(idx-step, 0), true
	case "pgdown":
		if n == 0 {
			return idx, true
		}
		return min(idx+step, n-1), true
	}
	return idx, false
}

func fitRows(height, chrome int) int {
	avail := height - chrome
	if avail < 1 {
		return 0
	}
	if avail > dialogRows {
		return dialogRows
	}
	return avail
}

// clipHeight keeps s to at most n lines so a modal never pushes the
// reserved footer off the terminal. lipgloss.Place centres a box and
// will emit more rows than height when the box is taller than the body.
func clipHeight(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n")
}

// minModalWidth is the narrowest box a modal draws, whatever the window:
// its border, padding and a few cells of text. Sized from the window
// alone, the box's inner width went negative under eight columns and
// strings.Repeat panicked on the rule under the search field.
const minModalWidth = 8

// modalBoxWidth is the width of a modal's box in a window width wide.
func modalBoxWidth(width int) int {
	return max(min(dialogWidth, width-4), minModalWidth)
}

// connectView draws the modal centred in the body area.
func (m *model) connectView(height int) string {
	c := m.connect
	w := modalBoxWidth(m.width)
	inner := w - 4 // border + padding
	c.field.Width = inner - 3
	var lines []string
	add := func(s string) { lines = append(lines, truncateLine(s, inner)) }

	add(m.styles.key.Render(m.dialogTitle()) + "  " + m.breadcrumb())
	if ctx := m.dialogContext(); ctx != "" {
		add(m.styles.dim.Render(ctx))
	}
	add("")
	add(m.styles.accent.Render("› ") + c.field.View())
	add(m.styles.faint.Render(strings.Repeat("─", inner)))
	if c.problem != "" {
		// Wrapped, not cut: the end of a failure is what to do about it.
		for i, l := range strings.Split(lipgloss.NewStyle().Width(inner-2).Render(c.problem), "\n") {
			prefix := "  "
			if i == 0 {
				prefix = "✗ "
			}
			style := m.styles.err
			if c.modelOnly {
				style = m.styles.warn // one provider of several; the list still works
			}
			add(style.Render(prefix + strings.TrimRight(l, " ")))
		}
	}
	switch c.step {
	case stepPick, stepModel:
		// Two border rows, the lines added above, the blank and the help
		// line below, and the "n of m" counter.
		status := ""
		switch {
		case c.confirm != "":
			status = m.styles.accent.Render(m.removeQuestion())
		case c.note != "":
			status = m.styles.key.Render(c.note)
		}
		chrome := len(lines) + 5
		if status != "" {
			chrome++
		}
		budget := fitRows(height, chrome)
		m.connect.rows = budget
		lines = append(lines, m.listLines(inner, budget)...)
		if status != "" {
			add("  " + status)
		}
	case stepName:
		add(m.styles.dim.Render("Used as the provider's name in the config file and in --provider."))
	case stepURL:
		add(m.styles.dim.Render("Edit the URL if your server lives elsewhere; enter keeps it."))
	case stepKeys:
		n := len(splitKeys(c.field.Value()))
		have := len(c.prov.Keys())
		switch {
		case n > 0:
			add(m.styles.dim.Render(fmt.Sprintf("%s entered · several keys are rotated when one is rate limited", textfmt.Plural(n, "key"))))
		case have > 0:
			add(m.styles.dim.Render(fmt.Sprintf("%s already configured · enter keeps them, or paste new ones", textfmt.Plural(have, "key"))))
		default:
			add(m.styles.dim.Render("Saved to " + shortPath(m.opts.ConfigPath) + " · hidden while typing"))
		}
	}
	add("")
	add(m.styles.faint.Render(m.dialogHelp()))
	box := m.styles.dialog.Width(w - 2).Render(strings.Join(lines, "\n"))
	return clipHeight(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, box), height)
}

func (m *model) dialogTitle() string {
	c := m.connect
	switch {
	case c.slot != "":
		return "Choose the " + c.slot + " model · " + c.providerLabel()
	case c.modelOnly:
		if c.step == stepPick {
			return "Choose a provider"
		}
		return "Choose a model"
	case c.step == stepPick:
		return "Connect to a provider"
	default:
		return "Connect · " + c.name
	}
}

func (m *model) breadcrumb() string {
	c := m.connect
	if c.modelOnly {
		return ""
	}
	steps := []struct {
		s connectStep
		l string
	}{{stepPick, "provider"}, {stepURL, "url"}, {stepKeys, "keys"}, {stepModel, "model"}}
	var parts []string
	for _, st := range steps {
		cur := st.s == c.step || (st.s == stepPick && c.step == stepName)
		if cur {
			parts = append(parts, m.styles.accent.Bold(true).Render(st.l))
		} else {
			parts = append(parts, m.styles.faint.Render(st.l))
		}
	}
	return strings.Join(parts, m.styles.faint.Render(" › "))
}

// dialogContext summarises what has been chosen so far.
func (m *model) dialogContext() string {
	c := m.connect
	if c.step == stepPick || c.step == stepName {
		return ""
	}
	if c.modelOnly && c.slot == "" {
		return "now " + m.opts.Agent.Settings().Model + " · " + m.opts.Config.Provider
	}
	parts := []string{c.prov.Type + " API"}
	if c.step > stepURL && c.prov.BaseURL != "" {
		parts = append(parts, c.prov.BaseURL)
	}
	if c.step > stepKeys {
		switch n := len(c.prov.Keys()); {
		case n == 1:
			parts = append(parts, "1 key")
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d keys", n))
		default:
			parts = append(parts, "no key")
		}
	}
	return strings.Join(parts, " · ")
}

func (m *model) listLines(inner, budget int) []string {
	c := m.connect
	rows, idx := m.visible()
	var out []string
	if len(rows) == 0 {
		switch {
		case c.step == stepModel && c.loading:
			out = append(out, "  "+m.styles.dim.Render(m.spinner.View()+" fetching models from "+hostOf(c.prov.BaseURL)+"…"))
		case c.step == stepModel && c.loadErr != "":
			for _, l := range strings.Split(lipgloss.NewStyle().Width(inner-2).Render(c.loadErr), "\n") {
				out = append(out, "  "+m.styles.warn.Render(strings.TrimRight(l, " ")))
			}
			out = append(out, "  "+m.styles.dim.Render("type the model id and press enter"))
		case c.step == stepPick && strings.HasPrefix(strings.TrimSpace(c.field.Value()), "/"):
			out = append(out, "  "+m.styles.dim.Render("enter runs "+strings.TrimSpace(c.field.Value())))
		case c.field.Value() != "" && c.problem == "":
			// With a problem shown above, "nothing matches" said it twice.
			out = append(out, "  "+m.styles.dim.Render("nothing matches"))
		}
		return out
	}
	return renderRows(m.styles, rows, idx, inner, budget)
}

// matchRows keeps the rows whose key contains every word of the query, so
// "gpt mini" finds a model however its parts are ordered.
func matchRows(src []row, query string) []row {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	var out []row
	for _, r := range src {
		key := strings.ToLower(r.key)
		ok := true
		for _, w := range words {
			if !strings.Contains(key, w) {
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

// looseRows is matchRows that forgives: when no row has the words as
// written, the rows they loosely match (see textfmt.Loose), the closest
// first and a section's rows kept together. guessed says so.
func looseRows(src []row, query string) (out []row, guessed bool) {
	words := strings.Fields(strings.ToLower(query))
	out = matchRows(src, query)
	if len(out) == 0 {
		cost := []int{}
		best := map[string]int{}
		for _, r := range src {
			key, total, ok := textfmt.Lower(r.key), 0, true
			for _, w := range words {
				c, _, found := textfmt.Loose(key, []rune(w))
				total, ok = total+c, ok && found
			}
			if !ok {
				continue
			}
			if b, seen := best[r.section]; !seen || total < b {
				best[r.section] = total
			}
			out, cost = append(out, r), append(cost, total)
		}
		order := make([]int, len(out))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int {
			x, y := out[a].section, out[b].section
			return cmp.Or(cmp.Compare(best[x], best[y]), cmp.Compare(x, y), cmp.Compare(cost[a], cost[b]))
		})
		sorted := make([]row, len(out))
		for i, at := range order {
			sorted[i] = out[at]
		}
		out, guessed = sorted, len(sorted) > 0
	}
	for i := range out {
		out[i].words = words
	}
	return out, guessed
}

// markHits draws cell in base with the letters the words matched
// underlined, on top of whatever base does, so it reads on the selected
// row too and adds nothing where colour and styles are off.
func markHits(cell string, words []string, base lipgloss.Style) string {
	text := textfmt.Lower(cell)
	hit := make([]bool, len(text))
	found := false
	for _, w := range words {
		_, at, _ := textfmt.Loose(text, []rune(w))
		for _, i := range at {
			// Not the padding, nor the mark of a cell cut short.
			if text[i] != ' ' && text[i] != '…' {
				hit[i], found = true, true
			}
		}
	}
	if !found {
		return base.Render(cell)
	}
	var sb strings.Builder
	runes := []rune(cell)
	for from, i := 0, 1; i <= len(runes); i++ {
		if i < len(runes) && hit[i] == hit[from] {
			continue
		}
		style := base
		if hit[from] {
			style = base.Underline(true)
		}
		sb.WriteString(style.Render(string(runes[from:i])))
		from = i
	}
	return sb.String()
}

// fits reports whether a window starting at start still draws row idx
// within budget lines, counting the section headings it must emit.
func fits(rows []row, start, idx, budget int) bool {
	used, section := 0, ""
	if start > 0 {
		section = rows[start-1].section
	}
	for i := start; i < len(rows); i++ {
		if rows[i].section != "" && rows[i].section != section {
			section = rows[i].section
			used++
		}
		used++
		if used > budget {
			return false
		}
		if i == idx {
			return true
		}
	}
	return false
}

// renderRows draws a window of a row list with its sections, columns and
// highlight. Every searchable list in the interface goes through it.
// budget is the number of screen lines the window may occupy, section
// headings included, so a short terminal gets a shorter list rather than
// a box taller than the screen.
func renderRows(sty *styles, rows []row, idx, inner, budget int) []string {
	if len(rows) == 0 {
		return nil
	}
	if budget <= 0 {
		budget = dialogRows
	}
	widths := columnWidths(rows, inner-4)
	// Section headings take a line too, so the window that holds the
	// highlight is found by walking the start forward, towards idx, until
	// idx is drawn. The walk starts at the top as well: from 0 a heading
	// could push the highlighted row out of a short window, which then
	// showed a list with no highlight in it. It stops at idx, because past
	// it idx is never drawn — and walking on ran start off the end of the
	// list, which panicked a one-row window.
	idx = min(max(idx, 0), len(rows)-1)
	start := max(idx-budget+1, 0)
	for start < idx && !fits(rows, start, idx, budget) {
		start++
	}
	var out []string
	section := ""
	if start > 0 {
		section = rows[start-1].section
	}
	shown := 0
draw:
	for i := start; i < len(rows) && len(out) < budget; i++ {
		r := rows[i]
		if r.section != "" && r.section != section {
			section = r.section
			switch {
			case len(out)+2 <= budget:
				out = append(out, sty.section.Render(section))
			case i != idx:
				break draw // a heading with no row under it says nothing
			}
			// A window too short for the highlighted row's heading still
			// draws the row: it is the one the user is choosing.
		}
		shown++
		// The last column takes what is left after the tag.
		last := inner - 2
		for _, w := range widths[:len(widths)-1] {
			last -= w + 2
		}
		if tag := r.shownTag(); tag != "" {
			last -= lipgloss.Width(tag) + 2
		}
		var cells []string
		for j, cell := range r.cells {
			if j < len(widths)-1 {
				cell = pad(cell, widths[j])
			} else {
				cell = pad(cell, max(last, 4))
			}
			// The last column is a description; letters lit up in a price
			// would say nothing.
			switch {
			case i == idx && j == 0:
				cell = markHits(cell, r.words, sty.selected)
			case j == 0:
				// Only the highlighted name is in the accent: with all of
				// them in it, none stood out.
				cell = markHits(cell, r.words, lipgloss.NewStyle())
			case j == len(r.cells)-1 && i == idx:
				cell = sty.dim.Render(cell) // faint is lost on the highlight
			case j == len(r.cells)-1:
				cell = sty.faint.Render(cell)
			default:
				cell = markHits(cell, r.words, lipgloss.NewStyle())
			}
			cells = append(cells, cell)
		}
		line := strings.Join(cells, "  ")
		if tag := r.shownTag(); tag != "" {
			line += "  " + sty.tag.Render(tag)
		}
		if i == idx {
			line = sty.accent.Render("▸ ") + line
		} else {
			line = "  " + line
		}
		// The mark makes the row clickable (see zones.go).
		line = truncateLine(line, inner)
		if i == idx {
			line = on(sty.surf.chosen, line, inner)
		}
		out = append(out, zoneMark("row:"+strconv.Itoa(i))+line)
	}
	if shown < len(rows) {
		out = append(out, sty.faint.Render(fmt.Sprintf("  %d of %d", idx+1, len(rows))))
	}
	return out
}

// columnWidths sizes every column but the last to its widest cell, capped
// so the row fits.
func columnWidths(rows []row, avail int) []int {
	if len(rows) == 0 {
		return nil
	}
	n := len(rows[0].cells)
	widths := make([]int, n)
	for _, r := range rows {
		for j, c := range r.cells {
			if j < n-1 {
				widths[j] = max(widths[j], lipgloss.Width(c))
			}
		}
	}
	cap := avail / max(n, 1)
	if n == 2 {
		cap = avail * 2 / 3 // a name and a few words about it
	}
	for j := range widths {
		widths[j] = min(widths[j], cap)
	}
	return widths
}

func pad(s string, w int) string {
	s = truncateLine(s, w)
	if d := w - lipgloss.Width(s); d > 0 {
		s += strings.Repeat(" ", d)
	}
	return s
}

func (m *model) dialogHelp() string {
	c := m.connect
	switch c.step {
	case stepPick:
		if c.modelOnly {
			return "↑↓ move · enter lists models · /connect adds providers · esc close"
		}
		if c.confirm != "" {
			return "y removes it · any other key keeps it"
		}
		if r, ok := m.savedRow(); ok && m.opts.Config.RemoveRefusal(r.name, m.opts.Provider) == nil {
			return "↑↓ move · enter select · ctrl+d remove · esc close"
		}
		return "↑↓ move · enter select · esc close"
	case stepModel:
		rows, idx := m.visible()
		back := "esc back"
		if c.modelOnly {
			back = "esc close"
			if c.slot == "" {
				back = "ctrl+p providers · esc close"
			}
		}
		if len(rows) == 0 && strings.TrimSpace(c.field.Value()) != "" {
			return fmt.Sprintf("enter uses %q as the model id · %s", strings.TrimSpace(c.field.Value()), back)
		}
		if len(rows) > 0 {
			if rows[idx].typed {
				return fmt.Sprintf("enter uses %q as the model id · ↓ guesses · %s", rows[idx].name, back)
			}
			if c.slot == "" {
				back = "* favorite · " + back
			}
			return "enter uses it · " + back
		}
		return "↑↓ move · enter select · " + back
	default:
		return "enter continue · esc back"
	}
}
