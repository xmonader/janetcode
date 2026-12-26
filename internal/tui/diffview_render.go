package tui

// Drawing /diff view. Rows are cheap descriptions of the current file;
// only those in the window are styled.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	dvHead = iota // a hunk's header
	dvCode        // a line, or in split view a pair
	dvText        // a note
	dvNote        // a line of a comment
)

type dvRow struct {
	kind        int
	hunk        int
	left, right int // lines of the hunk; -1 for none. Unified uses left.
	text        string
}

// first is the line a row stands for: the old side's if it has one.
func (r dvRow) first() int {
	if r.left >= 0 {
		return r.left
	}
	return r.right
}

// dvNumbers are each line's numbers in the old and the new file. A removed
// line's new number is that of the line after it, as /diff comment counts.
func dvNumbers(h diffHunk) (old, new []int) {
	o, n := h.oldStart, h.newStart
	for _, l := range h.lines {
		old, new = append(old, o), append(new, n)
		switch {
		case l.marker():
		case l.kind == '+':
			n++
		case l.kind == '-':
			o++
		default:
			o, n = o+1, n+1
		}
	}
	return old, new
}

func (m *model) dvListShown() bool {
	v := m.dv.view
	return v.list > 0 || v.list == 0 && m.width >= dvListMinWidth
}

// dvListWidth is the file list's columns, its border not counted; 0 when
// it is hidden.
func (m *model) dvListWidth() int {
	if !m.dvListShown() {
		return 0
	}
	return min(max(m.width/4, 26), 44, m.width/2)
}

func (m *model) dvPaneWidth() int {
	if w := m.dvListWidth(); w > 0 {
		return max(m.width-w-1, 1)
	}
	return max(m.width, 1)
}

// dvBodyHeight is what is left between the title and the key line.
func (m *model) dvBodyHeight() int { return max(m.height-2, 1) }

func (m *model) dvSplit() bool { return m.dv.split && m.dvPaneWidth() >= dvSplitMinWidth }

// dvRows builds the current file's rows if the file or the shape of the
// pane changed, and then makes any pending jump.
func (m *model) dvRows() {
	v := m.dv.view
	_, b := v.current()
	w, split := m.dvPaneWidth(), m.dvSplit()
	if b == nil {
		v.rows = nil
		return
	}
	if v.rows != nil && v.rowsW == w && v.rowsSplit == split {
		return
	}
	v.rowsW, v.rowsSplit, v.rows = w, split, []dvRow{}
	note := func(hunk int, s string) {
		for _, l := range strings.Split(ansi.Wrap(s, max(w-2, 1), ""), "\n") {
			v.rows = append(v.rows, dvRow{kind: dvText, hunk: hunk, left: -1, right: -1, text: l})
		}
	}
	if b.note != "" {
		note(-1, b.note)
	}
	f, _ := v.current()
	comments := m.dvComments(f)
	shown := make([]bool, len(comments))
	comment := func(hunk, i int, where string) {
		shown[i] = true
		c := comments[i]
		if v.stale[dvCommentKey(c)] {
			where += " (the diff changed since)"
		}
		for _, l := range strings.Split(ansi.Wrap("● "+where+clean(c.Text), max(w-2, 1), ""), "\n") {
			v.rows = append(v.rows, dvRow{kind: dvNote, hunk: hunk, left: -1, right: -1, text: l})
		}
	}
	// A comment on a whole file, and then one whose lines are gone.
	last := map[int]bool{}
	for _, h := range b.hunks {
		_, new := dvNumbers(h.diffHunk)
		for j, l := range h.lines {
			if l.kind != '-' && !l.marker() {
				last[new[j]] = true
			}
		}
	}
	for i, c := range comments {
		switch {
		case c.From == 0:
			comment(-1, i, "")
		case !last[c.To]:
			comment(-1, i, "on "+strings.TrimPrefix(c.Ref(), c.Path+":")+": ")
		}
	}
	for i, h := range b.hunks {
		_, new := dvNumbers(h.diffHunk)
		v.rows = append(v.rows, dvRow{kind: dvHead, hunk: i, left: -1, right: -1,
			text: fmt.Sprintf("hunk %d/%d  %s", i+1, len(b.hunks), h.head)})
		code := func(l, r int) {
			v.rows = append(v.rows, dvRow{kind: dvCode, hunk: i, left: l, right: r})
			// Comments go under the new-side line they end on.
			j := r
			if j < 0 {
				j = l
			}
			if h.lines[j].kind == '-' || h.lines[j].marker() {
				return
			}
			for k, c := range comments {
				if !shown[k] && c.From != 0 && c.To == new[j] {
					comment(i, k, "")
				}
			}
		}
		if !split {
			for j := range h.lines {
				code(j, -1)
			}
			continue
		}
		// A run of removed lines sits beside the added lines that follow it.
		var dels, adds []int
		flush := func() {
			for k := 0; k < max(len(dels), len(adds)); k++ {
				l, r := -1, -1
				if k < len(dels) {
					l = dels[k]
				}
				if k < len(adds) {
					r = adds[k]
				}
				code(l, r)
			}
			dels, adds = nil, nil
		}
		for j, l := range h.lines {
			switch {
			case l.marker():
			case l.kind == '-':
				if len(adds) > 0 {
					flush()
				}
				dels = append(dels, j)
			case l.kind == '+':
				adds = append(adds, j)
			default:
				flush()
				code(j, j)
			}
		}
		flush()
	}
	if v.jump != 0 {
		v.cur, v.off = 0, 0
		var heads []int
		for i, r := range v.rows {
			if r.kind == dvHead {
				heads = append(heads, i)
			}
		}
		if len(heads) > 0 {
			h := heads[0]
			if v.jump < 0 {
				h = heads[len(heads)-1]
			}
			v.cur, v.off = v.changedRow(h), h
			if v.jump > 0 {
				v.off = 0
			}
		}
		v.jump = 0
	}
	v.move(0)
}

// diffViewScreen is the whole frame while the viewer is up.
func (m *model) diffViewScreen() string {
	v := m.dv.view
	h := m.dvBodyHeight()
	var body []string
	switch {
	case v.help:
		body = m.dvHelp()
	case v.loading && len(v.files) == 0:
		body = []string{m.styles.dim.Render("  reading the diff…")}
	case len(v.files) == 0:
		body = []string{m.styles.dim.Render("  no changes: the working tree is clean · q closes")}
	default:
		body = m.dvPane(h)
		if listW := m.dvListWidth(); listW > 0 {
			list := m.dvListLines(listW, h)
			sep := m.styles.faint.Render("│")
			for i := range list {
				line := ""
				if i < len(body) {
					line = body[i]
				}
				list[i] += sep + line
			}
			body = list
		}
	}
	for len(body) < h {
		body = append(body, "")
	}
	lines := append([]string{m.dvTitle()}, body[:h]...)
	lines = append(lines, m.dvFooter())
	for i := range lines {
		lines[i] = fitLine(lines[i], m.width)
	}
	return clipHeight(strings.Join(lines, "\n"), m.height)
}

func (m *model) dvTitle() string {
	v := m.dv.view
	title := m.styles.key.Render("diff vs HEAD")
	if v.base != "" {
		from := v.from
		if len(from) > 8 {
			from = from[:8]
		}
		title = m.styles.key.Render("diff vs merge base with "+clean(v.base)) +
			m.styles.dim.Render(" ("+from+") · read-only")
	}
	f, b := v.current()
	if b == nil && len(v.files) == 0 {
		return title
	}
	title += m.styles.dim.Render(fmt.Sprintf(" · file %d/%d · ", v.file+1, len(v.files)))
	title += clean(f.path) + m.styles.dim.Render(" · "+dvStatus(f.status)) + " " +
		m.styles.diffAdd.Render("+"+strconv.Itoa(f.add)) + " " + m.styles.diffDel.Render("-"+strconv.Itoa(f.del))
	if _, ok := m.dv.reviewed[dvKey(v.from, f.path)]; ok {
		title += m.styles.ok.Render(" · reviewed")
	}
	if m.dvSplit() {
		title += m.styles.dim.Render(" · split")
	}
	return title
}

func dvStatus(s byte) string {
	switch s {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	case 'T':
		return "type changed"
	case 'U':
		return "unmerged"
	case '?':
		return "untracked"
	}
	return "modified"
}

func (m *model) dvFooter() string {
	v := m.dv.view
	switch {
	case v.writing != nil:
		label := m.styles.key.Render("comment on " + clean(v.writing.comment.Ref()) + " ")
		v.writing.field.Width = max(m.width-lipgloss.Width(label)-4, 8)
		return label + v.writing.field.View()
	case v.confirm != nil:
		return m.styles.warn.Render(fmt.Sprintf("revert hunk %d of %s? y reverts it, any other key keeps it",
			v.confirm.n, clean(v.confirm.file.path)))
	}
	if v.note != "" {
		return m.styles.warn.Render(v.note)
	}
	act := "c comment · x revert · "
	if v.base != "" {
		act = ""
	}
	keys := "? help · q close · ]/[ hunk · n/p file · " + act + "v split · m reviewed · f files"
	if n := len(m.opts.Agent.DiffComments()); n > 0 {
		keys = fmt.Sprintf("s sends %d comment(s) · ", n) + keys
	}
	return m.styles.faint.Render(keys)
}

func (m *model) dvHelp() []string {
	var out []string
	for _, k := range [][2]string{
		{"j k ↑ ↓", "move a line"},
		{"pgup pgdn b space", "move a page (ctrl+u ctrl+d half)"},
		{"g G", "first and last line"},
		{"] [", "next and previous hunk"},
		{"n p", "next and previous file"},
		{"v", "unified or side by side"},
		{"m", "mark the file reviewed, or unmark it"},
		{"c", "comment on the line under the cursor"},
		{"s", "send the comments"},
		{"x", "revert the hunk under the cursor (asks first)"},
		{"f", "show or hide the file list"},
		{"r", "read the diff again"},
		{"q esc", "close"},
	} {
		out = append(out, "  "+m.styles.key.Render(fmt.Sprintf("%-18s", k[0]))+" "+k[1])
	}
	return append(out, "", m.styles.faint.Render("  any key goes back"))
}

// dvListLines is the file list: h rows of width w, keeping the current
// file in sight.
func (m *model) dvListLines(w, h int) []string {
	v := m.dv.view
	v.listTop = max(min(v.listTop, v.file, len(v.files)-h), v.file-h+1, 0)
	out := make([]string, h)
	for row := range out {
		i := v.listTop + row
		if i >= len(v.files) {
			out[row] = strings.Repeat(" ", w)
			continue
		}
		f := v.files[i]
		mark, seen := " ", " "
		if i == v.file {
			mark = m.styles.accent.Render("▸")
		}
		if _, ok := m.dv.reviewed[dvKey(v.from, f.path)]; ok {
			seen = m.styles.ok.Render("✓")
		}
		counts := "+" + strconv.Itoa(f.add) + " -" + strconv.Itoa(f.del)
		if f.binary {
			counts = "bin"
		}
		// The end of a path names the file, so the front is what is cut.
		path := clean(f.path)
		if room := w - len(counts) - 6; lipgloss.Width(path) > room {
			path = ansi.TruncateLeft(path, lipgloss.Width(path)-max(room-1, 0), "…")
		}
		if i == v.file {
			path = m.styles.selected.Render(path)
		}
		left := mark + seen + m.styles.dim.Render(string(f.status)) + " " + path
		gap := max(w-lipgloss.Width(left)-len(counts)-1, 1)
		out[row] = dvPad(left+strings.Repeat(" ", gap)+m.styles.faint.Render(counts), w)
	}
	return out
}

// dvPad cuts or fills s to exactly w columns.
func dvPad(s string, w int) string {
	s = fitLine(s, w)
	return s + strings.Repeat(" ", max(w-lipgloss.Width(s), 0))
}

// dvPane is the h visible rows of the current file.
func (m *model) dvPane(h int) []string {
	v := m.dv.view
	m.dvRows()
	_, b := v.current()
	if b == nil {
		return []string{m.styles.dim.Render("  reading…")}
	}
	v.off = max(min(v.off, len(v.rows)-h), 0)
	v.off = max(min(v.off, v.cur), v.cur-h+1)
	gws := make([]diffHunk, len(b.hunks))
	for i := range b.hunks {
		gws[i] = b.hunks[i].diffHunk
	}
	gw := diffGutter(gws)
	var out []string
	for i := v.off; i < len(v.rows) && len(out) < h; i++ {
		out = append(out, m.dvRowView(b, v.rows[i], gw, v.rowsW, i == v.cur))
	}
	return out
}

func (m *model) dvRowView(b *dvBody, r dvRow, gw, w int, cursor bool) string {
	lead := "  "
	if cursor {
		lead = "▸ "
	}
	switch r.kind {
	case dvHead:
		return m.styles.accent.Render(lead) + m.styles.section.Render(r.text)
	case dvText:
		return m.styles.accent.Render(lead) + m.styles.dim.Render(r.text)
	case dvNote:
		return m.styles.accent.Render(lead) + m.styles.warn.Render(r.text)
	}
	h := b.hunks[r.hunk].diffHunk
	old, new := dvNumbers(h)
	// The same pairing /diff uses to pick out the words that changed, and
	// in split view whatever sits side by side.
	del, add, paired := h.changePair()
	line := func(j, w int, lead string, mate int) string {
		l := h.lines[j]
		n := new[j]
		if l.kind == '-' {
			n = old[j]
		}
		var other *string
		if mate >= 0 && mate != j {
			other = &h.lines[mate].text
		}
		// renderDiffLine keeps two columns of its width free.
		return renderDiffLine(m.styles, l, n, gw, w+2, lead, other, false)
	}
	if !m.dv.view.rowsSplit {
		mate := -1
		switch {
		case paired && r.left == del:
			mate = add
		case paired && r.left == add:
			mate = del
		}
		return line(r.left, w, lead, mate)
	}
	lw := (w - 1) / 2
	left, right := lead, ""
	if r.left >= 0 {
		mate := r.right
		if r.left == r.right {
			mate = -1
		}
		left = line(r.left, lw, lead, mate)
	}
	if r.right >= 0 {
		mate := r.left
		if r.left == r.right {
			mate = -1
		}
		right = line(r.right, w-1-lw, "  ", mate)
		if r.left == r.right {
			// An unchanged line is numbered as each side numbers it.
			left = renderDiffLine(m.styles, h.lines[r.left], old[r.left], gw, lw+2, lead, nil, false)
		}
	}
	return dvPad(left, lw) + m.styles.faint.Render("│") + right
}
