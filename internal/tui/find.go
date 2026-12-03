package tui

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
)

// Finding text in the transcript (ctrl+f on an empty prompt, or /find).
// A bar in the status line takes the query, and every keystroke searches
// again: the matches are painted into the rows on screen, the current one
// drawn apart from the rest, and the view moves to keep it in sight. The
// search is over the transcript as it is drawn, line by line, so what it
// finds is what you can see once you get there. Tool output and thoughts
// that are folded away are searched too: a folded entry whose hidden text
// matches counts as one more match, and stepping onto it unfolds the
// entry. esc folds back what the search opened and returns the view to
// where it was.
//
// The case rule is smart-case, as in less and most editors: a query with
// an upper-case letter matches case exactly, one without ignores case.

// findHit is one match: n runes from rune column col of the transcript's
// line. A hit with e set stands for matches in the text entry e keeps
// folded away; it has no column, and line is the entry's last line so it
// sorts after whatever the entry shows of its own.
type findHit struct {
	line, col, n int
	e            *entry
}

// findHidden is a folded entry's hidden text with its case-folded copy,
// kept so a keystroke does not fold a long output again.
type findHidden struct {
	src, low string
}

// findBar is the open search. Closed is nil.
type findBar struct {
	q string
	// typing is whether keys edit the query. After enter or an arrow the
	// bar steps instead, so n and N can move without a modifier; ctrl+f
	// or / goes back to typing.
	typing bool
	hits   []findHit
	cur    int
	// anchor is the top line on screen when the bar opened: a new query
	// starts from the first match at or below it.
	anchor int
	// savedY and savedPinned are where the view was, for esc.
	savedY      int
	savedPinned bool
	// opened is the entries the search unfolded, folded again by esc.
	opened []*entry
	note   string

	// The scan's caches. lines is the scroller's slice last scanned, so a
	// keystroke over an unchanged transcript reuses plain and low (the
	// lines without escape sequences, and those case-folded) instead of
	// decoding every line again; scannedQ says whether hits are current.
	lines      []string
	plain, low []string
	scannedQ   string
	hidden     map[*entry]findHidden
}

// Highlight codes. Reverse video restores cleanly whatever colours the
// line had: switching it off returns to the line's own look. The current
// match is also bold and underlined so it stands apart without colour.
const (
	findOn     = "\x1b[7m"
	findOff    = "\x1b[27m"
	findCurOn  = "\x1b[1;4;7m"
	findCurOff = "\x1b[22;24;27m"
)

// foldRune is the case fold both sides of a match use. It maps one rune
// to one rune, so a rune column in the folded text names the same
// character in the original.
func foldRune(r rune) rune { return unicode.ToLower(r) }

func foldString(s string) string { return strings.Map(foldRune, s) }

// smartCase reports whether a query matches case exactly: it does when it
// has an upper-case letter.
func smartCase(q string) bool {
	for _, r := range q {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// needleFor is the query as the scan compares it.
func needleFor(q string) (needle string, exact bool) {
	if smartCase(q) {
		return q, true
	}
	return foldString(q), false
}

// escEnd is the end of the escape sequence that starts at s[i]: a CSI
// (colours, cursor moves) runs to its final byte, an OSC or other string
// sequence (a hyperlink) to its BEL or ST, and anything else is two bytes.
// The transcript holds only what the renderers wrote, so this is all it
// has to know; it is the one parser both the scan and the painter use, so
// a column found by one names the same character in the other.
func escEnd(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		return min(j+1, len(s))
	case ']', 'P', '_', '^', 'X':
		for j := i + 2; j < len(s); j++ {
			switch {
			case s[j] == 0x07:
				return j + 1
			case s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\':
				return j + 2
			}
		}
		return len(s)
	}
	return i + 2
}

// textEnd is the end of the run of text that starts at s[i].
func textEnd(s string, i int) int {
	if j := strings.IndexByte(s[i:], 0x1b); j >= 0 {
		return i + j
	}
	return len(s)
}

// visibleText is a styled line's printable text.
func visibleText(line string) string {
	if !strings.ContainsRune(line, 0x1b) {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			i = escEnd(line, i)
			continue
		}
		j := textEnd(line, i)
		b.WriteString(line[i:j])
		i = j
	}
	return b.String()
}

// matchCols lists the rune columns where needle occurs in hay, without
// overlaps.
func matchCols(hay, needle string) []int {
	if needle == "" || len(hay) < len(needle) {
		return nil
	}
	if !strings.Contains(hay, needle) {
		return nil
	}
	var cols []int
	ascii := len(hay) == utf8.RuneCountInString(hay)
	from, runes := 0, 0 // runes is the rune count of hay[:from]
	nr := utf8.RuneCountInString(needle)
	for {
		i := strings.Index(hay[from:], needle)
		if i < 0 {
			return cols
		}
		at := from + i
		if ascii {
			cols = append(cols, at)
		} else {
			runes += utf8.RuneCountInString(hay[from:at])
			cols = append(cols, runes)
			runes += nr
		}
		from = at + len(needle)
	}
}

// findPaint highlights runs of a styled line: spans[i] is a rune column
// and its length in runes, in order; cur is the column of the current
// match (-1 for none). An escape sequence is never split, and inside a
// match the highlight is switched on again after each one, since the
// line's own styling may reset it.
func findPaint(line string, spans [][2]int, cur int) string {
	if len(spans) == 0 {
		return line
	}
	var b strings.Builder
	b.Grow(len(line) + 16*len(spans))
	// sgr is the line's own styling in force, replayed after the current
	// match is switched off: its off code clears bold and underline, which
	// the line may have had before the match began.
	sgr := ""
	col, si := 0, 0
	inside, curOn := false, false
	on := func() string {
		if curOn {
			return findCurOn
		}
		return findOn
	}
	off := func() string {
		if curOn {
			return findCurOff
		}
		return findOff
	}
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			j := escEnd(line, i)
			seq := line[i:j]
			b.WriteString(seq)
			i = j
			if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				if seq == "\x1b[m" || seq == "\x1b[0m" {
					sgr = ""
				} else {
					sgr += seq
				}
			}
			if inside {
				b.WriteString(on())
			}
			continue
		}
		j := textEnd(line, i)
		seg := line[i:j]
		i = j
		for _, r := range seg {
			if inside && col == spans[si][0]+spans[si][1] {
				b.WriteString(off())
				if curOn {
					b.WriteString(sgr)
				}
				inside = false
				si++
			}
			if !inside && si < len(spans) && col == spans[si][0] {
				curOn = spans[si][0] == cur
				b.WriteString(on())
				inside = true
			}
			b.WriteRune(r)
			col++
		}
	}
	if inside {
		b.WriteString(off())
	}
	return b.String()
}

// hiddenText is what a folded entry keeps out of sight, "" when it is
// showing everything (expanded, verbose, or nothing to fold).
func (m *model) hiddenText(e *entry) string {
	if m.verbose || e.expanded || e.lineFrom < 0 || !e.expandable() {
		return ""
	}
	switch e.kind {
	case entryTool:
		if !e.done {
			return ""
		}
		return e.output
	case entryThinking:
		return e.text
	}
	return ""
}

// hiddenCount counts needle in e's hidden text.
func (f *findBar) hiddenCount(e *entry, src, needle string, exact bool) int {
	h, ok := f.hidden[e]
	if !ok || h.src != src {
		h = findHidden{src: src, low: foldString(src)}
		f.hidden[e] = h
	}
	if exact {
		return strings.Count(h.src, needle)
	}
	return strings.Count(h.low, needle)
}

// syncLines brings the plain-text caches up to the scroller's lines,
// decoding only the lines that changed. It reports whether anything did.
func (f *findBar) syncLines(lines []string) bool {
	if len(lines) == len(f.lines) && (len(lines) == 0 || &lines[0] == &f.lines[0]) {
		return false
	}
	plain := make([]string, len(lines))
	low := make([]string, len(lines))
	for i, l := range lines {
		if i < len(f.lines) && f.lines[i] == l {
			plain[i], low[i] = f.plain[i], f.low[i]
			continue
		}
		plain[i] = visibleText(l)
		low[i] = foldString(plain[i])
	}
	f.lines, f.plain, f.low = lines, plain, low
	return true
}

// findScan recomputes the matches when the query or the transcript
// changed since the last scan, keeping the current match when it is
// still there. A scan over an unchanged transcript only searches.
func (m *model) findScan() {
	f := m.fbar
	if f == nil {
		return
	}
	changed := f.syncLines(m.viewport.lines)
	if !changed && f.scannedQ == f.q {
		return
	}
	var key findHit
	had := f.cur < len(f.hits)
	if had {
		key = f.hits[f.cur]
	}
	f.scannedQ = f.q
	f.hits = f.hits[:0]
	if f.q == "" {
		f.cur = 0
		return
	}
	needle, exact := needleFor(f.q)
	text := f.low
	if exact {
		text = f.plain
	}
	nr := utf8.RuneCountInString(needle)
	for i, l := range text {
		for _, c := range matchCols(l, needle) {
			f.hits = append(f.hits, findHit{line: i, col: c, n: nr})
		}
	}
	f.hits = m.addHiddenHits(f.hits, needle, exact)
	if had {
		f.relocate(key)
	} else if f.cur >= len(f.hits) {
		f.cur = 0
	}
}

// addHiddenHits merges in one hit for each folded entry whose hidden text
// has more matches than its drawn lines show.
func (m *model) addHiddenHits(hits []findHit, needle string, exact bool) []findHit {
	var extra []findHit
	j := 0
	for _, e := range m.transcript.entries {
		src := m.hiddenText(e)
		if src == "" {
			continue
		}
		for j < len(hits) && hits[j].line < e.lineFrom {
			j++
		}
		// The first line is the entry's header (the command, "thinking"),
		// not the folded text: a match there, as when searching for the
		// file a tool just read, must not stand in for one in the output.
		shown := 0
		for k := j; k < len(hits) && hits[k].line <= e.lineTo; k++ {
			if hits[k].line > e.lineFrom {
				shown++
			}
		}
		if m.fbar.hiddenCount(e, src, needle, exact) > shown {
			extra = append(extra, findHit{line: e.lineTo, col: 1 << 30, e: e})
		}
	}
	if len(extra) == 0 {
		return hits
	}
	hits = append(hits, extra...)
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].line != hits[b].line {
			return hits[a].line < hits[b].line
		}
		return hits[a].col < hits[b].col
	})
	return hits
}

// relocate points cur at key again after a scan, or at the first match
// after where it was.
func (f *findBar) relocate(key findHit) {
	for i, h := range f.hits {
		if h == key {
			f.cur = i
			return
		}
	}
	for i, h := range f.hits {
		if h.line > key.line || (h.line == key.line && h.col >= key.col) {
			f.cur = i
			return
		}
	}
	f.cur = max(0, len(f.hits)-1)
}

// pick makes the current match the first one at or below line, or the
// last one when every match is above it.
func (f *findBar) pick(line int) {
	f.cur = max(0, len(f.hits)-1)
	for i, h := range f.hits {
		if h.line >= line {
			f.cur = i
			return
		}
	}
}

// showLine is the line the view moves to for a hit: the first line of a
// folded entry, where its header is.
func (h findHit) showLine() int {
	if h.e != nil {
		return h.e.lineFrom
	}
	return h.line
}

// counter is "3 of 17", "no match", or "" before anything is typed.
func (f *findBar) counter() string {
	switch {
	case f.q == "":
		return ""
	case len(f.hits) == 0:
		return "no match"
	}
	return fmt.Sprintf("%d of %d", f.cur+1, len(f.hits))
}

// paintLine is the scroller's hook: line i with the matches on it
// highlighted. Only the lines on screen come through here, so the cost of
// a keystroke does not grow with the transcript.
func (f *findBar) paintLine(i int, line string) string {
	if f.q == "" || len(f.hits) == 0 {
		return line
	}
	lo := sort.Search(len(f.hits), func(k int) bool { return f.hits[k].line >= i })
	cur := -1
	var spans [][2]int
	for k := lo; k < len(f.hits) && f.hits[k].line == i; k++ {
		h := f.hits[k]
		if h.e != nil {
			continue
		}
		if k == f.cur {
			cur = h.col
		}
		spans = append(spans, [2]int{h.col, h.n})
	}
	if f.cur < len(f.hits) {
		// The current match being in folded text marks the entry's
		// header: the whole of its text, as one current match.
		if h := f.hits[f.cur]; h.e != nil && h.e.lineFrom == i && i < len(f.plain) {
			p := f.plain[i]
			lead := utf8.RuneCountInString(p) - utf8.RuneCountInString(strings.TrimLeft(p, " "))
			n := utf8.RuneCountInString(strings.TrimSpace(p))
			if n > 0 {
				return findPaint(line, [][2]int{{lead, n}}, lead)
			}
		}
	}
	return findPaint(line, spans, cur)
}

// openFind opens the bar, with q already in it when given (/find q).
func (m *model) openFind(q string) tea.Cmd {
	m.noteUse("ctrl+f")
	f := &findBar{
		q:           q,
		typing:      q == "",
		anchor:      m.viewport.YOffset,
		savedY:      m.viewport.YOffset,
		savedPinned: m.pinned,
		hidden:      map[*entry]findHidden{},
	}
	m.fbar = f
	m.viewport.paint = f.paintLine
	m.findScan()
	f.pick(f.anchor)
	m.findReveal()
	cmd := m.syncPinned()
	m.refresh(false)
	return cmd
}

// closeFind closes the bar, folds back what the search unfolded and puts
// the view back where it was when the bar opened.
func (m *model) closeFind() tea.Cmd {
	f := m.fbar
	if f == nil {
		return nil
	}
	m.fbar = nil
	m.viewport.paint = nil
	if f.q != "" {
		m.findLast = f.q
	}
	for _, e := range f.opened {
		e.expanded, e.final = false, false
	}
	m.refresh(false)
	if f.savedPinned {
		m.viewport.GotoBottom()
	} else {
		m.viewport.SetYOffset(f.savedY)
	}
	cmd := m.syncPinned()
	m.refresh(false)
	return cmd
}

// findReveal scrolls the current match into view, centred when it was
// off screen, and says where it is when it is folded away.
func (m *model) findReveal() {
	f := m.fbar
	if f.cur >= len(f.hits) {
		return
	}
	h := f.hits[f.cur]
	if h.e != nil && f.note == "" {
		f.note = "in folded output · enter unfolds it"
	}
	line := h.showLine()
	vp := &m.viewport
	if line < vp.YOffset || line >= vp.YOffset+vp.Height {
		vp.SetYOffset(line - vp.Height/2)
	}
}

// unfoldHit opens the folded entry the current hit stands for and makes
// the current match its first (dir > 0) or last match. It reports whether
// the current hit was one to open.
func (m *model) unfoldHit(dir int) bool {
	f := m.fbar
	if f.cur >= len(f.hits) || f.hits[f.cur].e == nil {
		return false
	}
	e := f.hits[f.cur].e
	e.expanded, e.final = true, false
	f.opened = append(f.opened, e)
	m.refresh(false) // redraws the entry
	// Unfolding a short output can draw exactly what was drawn before
	// (its matches were only split across wrapped rows), and then refresh
	// does not rescan: the folded hit would stay and the step land on it
	// again for ever. The entry is unfolded now, so a scan drops it.
	f.scannedQ = "\x00"
	m.findScan()
	in := -1
	for i, h := range f.hits {
		if h.e == nil && h.line >= e.lineFrom && h.line <= e.lineTo {
			in = i
			if dir > 0 {
				break
			}
		}
	}
	if in >= 0 {
		f.cur = in
		f.note = "unfolded the output"
	} else {
		// Unfolded, yet the match is not drawn (cut at the width, say):
		// carry on from where the entry was.
		f.relocate(findHit{line: e.lineFrom})
		f.note = "unfolded the output; the match is not drawn"
	}
	return true
}

// findStep moves to the next (dir > 0) or previous match, wrapping round.
// A step that starts on or lands on a folded entry's match unfolds it.
func (m *model) findStep(dir int) {
	f := m.fbar
	n := len(f.hits)
	if n == 0 {
		return
	}
	if !m.unfoldHit(dir) {
		prev := f.cur
		f.cur = ((f.cur+dir)%n + n) % n
		if dir > 0 && f.cur < prev || dir < 0 && f.cur > prev {
			f.note = "wrapped round"
		}
		if f.hits[f.cur].e != nil {
			m.unfoldHit(dir)
		}
	}
	m.findReveal()
}

// findEdited runs the search again after the query changed.
func (m *model) findEdited() {
	f := m.fbar
	m.findScan()
	f.pick(f.anchor)
	m.findReveal()
}

// handleFindKey reads the keyboard while the bar is open.
func (m *model) handleFindKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	f := m.fbar
	f.note = ""
	name := keyName(msg)
	if a, ok := m.keys.Lookup(name); ok && a == keymap.Find {
		// The key that opened the bar goes back to editing the query.
		f.typing = true
		m.refresh(false)
		return nil, true
	}
	switch {
	case name == "esc", name == "ctrl+c":
		return m.closeFind(), true
	case name == "enter", name == "tab", name == "down", name == "ctrl+n":
		f.typing = false
		m.findStep(1)
	case name == "shift+enter", name == "alt+enter", name == "shift+tab", name == "up", name == "ctrl+p":
		f.typing = false
		m.findStep(-1)
	case name == "pgup", name == "pgdown":
		return m.scroll(msg), true
	case name == "backspace", name == "ctrl+h":
		f.typing = true
		if r := []rune(f.q); len(r) > 0 {
			f.q = string(r[:len(r)-1])
		}
		m.findEdited()
	case name == "ctrl+u", name == "ctrl+w":
		f.typing = true
		f.q = ""
		m.findEdited()
	case msg.Type == tea.KeySpace:
		if f.typing {
			f.q += " "
			m.findEdited()
		}
	case msg.Type == tea.KeyRunes && !msg.Alt:
		txt := string(msg.Runes)
		if !f.typing && !msg.Paste {
			switch txt {
			case "n":
				m.findStep(1)
			case "N":
				m.findStep(-1)
			case "/":
				f.typing = true
			}
			break
		}
		f.q += strings.ReplaceAll(sanitize(strings.ReplaceAll(txt, "\n", " ")), "\r", "")
		m.findEdited()
	}
	cmd := m.syncPinned()
	m.refresh(false)
	return cmd, true
}

// findStatus is the status line while the bar is open.
func (m *model) findStatus() string {
	f := m.fbar
	s := "find: " + f.q
	if f.typing {
		s += "▍"
	}
	if c := f.counter(); c != "" {
		s += "  " + c
	}
	legend := "enter next · ↑↓ prev/next · esc back"
	if !f.typing {
		legend = "n next · N prev · / edit · esc back"
	}
	if f.note != "" {
		legend = f.note + " · " + legend
	}
	return s + " · " + legend
}

// cmdFind is /find: the bar opened with the query in it, or with the last
// one when none is given.
func (m *model) cmdFind(text string, fields []string) (tea.Cmd, bool) {
	q := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	if q == "" {
		q = m.findLast
	}
	return m.openFind(q), true
}
