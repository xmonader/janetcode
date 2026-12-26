package tui

// /diff view: the diff against HEAD on the whole screen, a file list on
// the left and the chosen file's hunks on the right. The state is here
// with the keys and the mouse; diffview_git.go reads the repository and
// diffview_render.go draws.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

const (
	// dvListMinWidth is the narrowest terminal that shows the file list
	// without being asked.
	dvListMinWidth = 90
	// dvSplitMinWidth is the narrowest diff pane drawn side by side.
	dvSplitMinWidth = 100
)

type diffView struct {
	gen       int    // which load the messages in flight belong to
	top, sub  string // the repository, and the project's path below it
	from      string // what the work tree is compared with
	base      string // the branch named to /diff view; "" is HEAD
	loading   bool
	files     []dvFile
	file      int
	bodies    map[string]*dvBody
	wanted    map[string]bool // bodies being read
	rows      []dvRow         // of the current file; nil until built
	rowsW     int             // the width rows were built for
	rowsSplit bool
	cur, off  int // the cursor's row, and the first row drawn
	listTop   int
	list      int // 0 shows the list when there is room; 1 shows, -1 hides
	jump      int // once the body arrives: its first hunk (1) or last (-1)
	help      bool
	note      string // the last key's answer, in place of the key line
	lastKey   time.Time
	writing   *dvWriting // a comment being typed
	confirm   *dvRevert  // a hunk waiting for y
	stale     map[string]bool
}

// dvWriting is a comment being typed about the lines at comment.
type dvWriting struct {
	comment agent.DiffComment
	hash    string // of the diff it is being written on
	field   textinput.Model
}

// dvRevert is a hunk x was pressed on.
type dvRevert struct {
	file dvFile
	hunk dvHunk
	n    int // its number in the file, from 1
}

// diffViewState is what /diff view keeps on the model between openings.
type diffViewState struct {
	view     *diffView
	gen      int
	split    bool
	reviewed map[string]string // file key → hash of the diff that was read
	held     time.Time         // see dvHeld
}

// diffViewMsg is a finished piece of git work for the viewer.
type diffViewMsg interface{ apply(m *model) tea.Cmd }

// openDiffView puts the viewer up and starts reading.
func (m *model) openDiffView(args []string) tea.Cmd {
	base := ""
	switch {
	case len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-"):
		m.transcript.errorf("usage: /diff view [branch or commit] (/diff ./view shows a file of that name)")
		m.refresh(false)
		return nil
	case len(args) == 1:
		base = args[0]
	}
	m.dv.gen++
	m.dv.view = &diffView{gen: m.dv.gen, base: base, loading: true}
	return m.dvList()
}

func (m *model) closeDiffView() {
	m.dv.view = nil
	m.refresh(false)
}

// yieldDiffView closes the viewer for anything that needs the user: a
// permission prompt, a question, a secret or another dialog must never be
// waiting behind it. Update calls it after every message.
func (m *model) yieldDiffView() {
	v := m.dv.view
	if v == nil || m.pending == nil && m.asking == nil && m.secreting == nil &&
		m.picker == nil && m.ov.kind == "" && m.connect == nil && m.wiz == nil {
		return
	}
	// Keys meant for the viewer must not answer what replaced it: n is
	// "next file" here and "deny" there.
	if time.Since(v.lastKey) < typingPause {
		m.dv.held = time.Now()
	}
	// A half-written comment is kept where ↑ brings it back.
	if w := v.writing; w != nil && strings.TrimSpace(w.field.Value()) != "" {
		m.hist.remember("/diff comment " + w.comment.Ref() + " " + w.field.Value())
	}
	m.note("/diff view closed: something needs your answer")
	m.closeDiffView()
}

// dvHeld swallows the keys that carry on from the viewer into the prompt
// that closed it, until they pause. ctrl+c is never held.
func (m *model) dvHeld(msg tea.KeyMsg) bool {
	if m.dv.held.IsZero() || msg.Type == tea.KeyCtrlC {
		return false
	}
	if time.Since(m.dv.held) >= typingPause {
		m.dv.held = time.Time{}
		return false
	}
	m.dv.held = time.Now()
	return true
}

// dvList reads the file list again, and checks the reviewed marks against
// what each marked file's diff is now.
func (m *model) dvList() tea.Cmd {
	v := m.dv.view
	v.loading = true
	msg := dvListMsg{gen: v.gen, seen: map[string]string{}}
	for k, hash := range m.dv.reviewed {
		msg.seen[k] = hash
	}
	life, cwd, base := m.life, m.opts.Cwd, v.base
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, gitTimeout)
		defer cancel()
		msg.top, msg.sub, msg.err = dvRepo(ctx, cwd)
		if msg.err == nil {
			if base == "" {
				msg.from, msg.err = dvHeadTree(ctx, msg.top)
			} else {
				msg.from, msg.err = dvMergeBase(ctx, msg.top, base)
			}
		}
		if msg.err == nil {
			msg.files, msg.err = dvFiles(ctx, msg.top, msg.from)
		}
		if msg.err != nil {
			return msg
		}
		var changed []string
		for _, f := range msg.files {
			key := dvKey(msg.from, f.path)
			if hash, ok := msg.seen[key]; ok {
				if b, err := dvLoad(ctx, msg.top, msg.from, f); err != nil || b.hash != hash {
					changed = append(changed, key)
				}
			}
		}
		for key := range msg.seen {
			path := strings.TrimPrefix(key, msg.from+"\x00")
			if path != key && !slices.ContainsFunc(msg.files, func(f dvFile) bool { return f.path == path }) {
				changed = append(changed, key)
			}
		}
		msg.changed = changed
		return msg
	}
}

func dvKey(from, path string) string { return from + "\x00" + path }

type dvListMsg struct {
	gen            int
	top, sub, from string
	files          []dvFile
	seen           map[string]string
	changed        []string // reviewed marks that no longer hold
	err            error
}

func (msg dvListMsg) apply(m *model) tea.Cmd {
	v := m.dv.view
	if v == nil || v.gen != msg.gen {
		return nil
	}
	if msg.err != nil {
		m.closeDiffView()
		m.transcript.errorf("%v", msg.err)
		m.refresh(false)
		return nil
	}
	for _, k := range msg.changed {
		delete(m.dv.reviewed, k)
	}
	// Stay on the file and line that were being read.
	path := ""
	if v.file < len(v.files) {
		path = v.files[v.file].path
	}
	v.loading = false
	v.top, v.sub, v.from, v.files = msg.top, msg.sub, msg.from, msg.files
	v.bodies, v.wanted, v.rows = map[string]*dvBody{}, map[string]bool{}, nil
	v.stale, v.confirm = map[string]bool{}, nil
	i := slices.IndexFunc(v.files, func(f dvFile) bool { return f.path == path })
	if i < 0 {
		i = max(min(v.file, len(v.files)-1), 0)
		v.cur, v.off, v.jump = 0, 0, 1
	}
	v.file = i
	return m.dvBodyCmd()
}

// dvBodyCmd reads the current file's diff unless it is here or on its way.
func (m *model) dvBodyCmd() tea.Cmd {
	v := m.dv.view
	if v.file >= len(v.files) {
		return nil
	}
	f := v.files[v.file]
	if v.bodies[f.path] != nil {
		v.land()
		return nil
	}
	if v.wanted[f.path] {
		return nil
	}
	v.wanted[f.path] = true
	msg := dvBodyMsg{gen: v.gen, path: f.path}
	life, top, from := m.life, v.top, v.from
	ag, comments := m.opts.Agent, m.dvComments(f)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, gitTimeout)
		defer cancel()
		b, err := dvLoad(ctx, top, from, f)
		if err != nil {
			b = &dvBody{note: "git diff: " + clean(err.Error())}
		}
		msg.body = b
		for _, c := range comments {
			if ag.DiffCommentStale(ctx, c) {
				msg.stale = append(msg.stale, dvCommentKey(c))
			}
		}
		return msg
	}
}

type dvBodyMsg struct {
	gen   int
	path  string
	body  *dvBody
	stale []string // comments the diff no longer reads as
}

func (msg dvBodyMsg) apply(m *model) tea.Cmd {
	v := m.dv.view
	if v == nil || v.gen != msg.gen {
		return nil
	}
	v.bodies[msg.path] = msg.body
	for _, k := range msg.stale {
		v.stale[k] = true
	}
	delete(v.wanted, msg.path)
	if key := dvKey(v.from, msg.path); m.dv.reviewed[key] != msg.body.hash {
		delete(m.dv.reviewed, key)
	}
	if v.file < len(v.files) && v.files[v.file].path == msg.path {
		v.rows = nil
		v.land()
	}
	return nil
}

// current is the file under the list's highlight and its diff, nil while
// that is being read.
func (v *diffView) current() (dvFile, *dvBody) {
	if v.file >= len(v.files) {
		return dvFile{}, nil
	}
	f := v.files[v.file]
	return f, v.bodies[f.path]
}

// show moves to file i, to its first hunk or, going backwards over a hunk
// boundary, its last.
func (m *model) dvShow(i, jump int) tea.Cmd {
	v := m.dv.view
	if i < 0 || i >= len(v.files) {
		v.note = "no more files that way"
		return nil
	}
	v.file, v.cur, v.off, v.rows, v.jump = i, 0, 0, nil, jump
	return m.dvBodyCmd()
}

// handleDiffViewKey reads the keyboard while the viewer is up.
func (m *model) handleDiffViewKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if v := m.dv.view; v.writing != nil {
		v.lastKey = time.Now()
		return m.dvWriteKey(msg), true
	}
	// Keys typed quickly can arrive as one message.
	if msg.Type == tea.KeyRunes && !msg.Paste && !msg.Alt && len(msg.Runes) > 1 {
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			if m.dv.view == nil {
				break
			}
			cmd, _ := m.handleDiffViewKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...), true
	}
	v := m.dv.view
	v.lastKey = time.Now()
	k := keyName(msg)
	if msg.Paste {
		return nil, true
	}
	v.note = ""
	if r := v.confirm; r != nil {
		v.confirm = nil
		if k == "y" || k == "Y" {
			return m.dvRevertCmd(*r), true
		}
		v.note = "not reverted"
		return nil, true
	}
	if v.help {
		v.help = false
		return nil, true
	}
	switch k {
	case "q", "esc", "ctrl+c":
		m.closeDiffView()
		return nil, true
	case "?":
		v.help = true
		return nil, true
	case "f":
		if m.dvListShown() {
			v.list = -1
		} else {
			v.list = 1
		}
		return nil, true
	case "r":
		if !v.loading {
			return m.dvList(), true
		}
		return nil, true
	}
	if v.loading {
		return nil, true
	}
	m.dvRows()
	page := m.dvBodyHeight()
	switch k {
	case "j", "down":
		v.move(1)
	case "k", "up":
		v.move(-1)
	case "pgdown", " ", "ctrl+f":
		v.off += page
		v.move(page)
	case "pgup", "b", "ctrl+b":
		v.off = max(v.off-page, 0)
		v.move(-page)
	case "ctrl+d":
		v.off += page / 2
		v.move(page / 2)
	case "ctrl+u":
		v.off = max(v.off-page/2, 0)
		v.move(-page / 2)
	case "g", "home":
		v.cur = 0
	case "G", "end":
		v.cur = max(len(v.rows)-1, 0)
	case "n":
		return m.dvShow(v.file+1, 1), true
	case "p":
		return m.dvShow(v.file-1, 1), true
	case "]":
		if !v.hunkStep(1) {
			return m.dvShow(v.file+1, 1), true
		}
	case "[":
		if !v.hunkStep(-1) {
			return m.dvShow(v.file-1, -1), true
		}
	case "v":
		switch {
		case m.dv.split:
			m.dv.split = false
		case m.dvPaneWidth() < dvSplitMinWidth:
			m.dv.split = true
			v.note = "split needs a wider diff pane (f hides the list): showing unified until then"
		default:
			m.dv.split = true
		}
		v.keepLine(func() { m.dvRows() })
	case "m":
		m.dvMark()
	case "c", "x":
		// /diff comment and /diff revert know lines and hunks of the
		// diff against HEAD only.
		switch {
		case v.base != "":
			v.note = "read-only against " + clean(v.base) + ": /diff view comments and reverts"
		case k == "c":
			m.dvStartComment()
		default:
			m.dvAskRevert()
		}
	case "s":
		if len(m.opts.Agent.DiffComments()) == 0 {
			v.note = "no comments to send: c writes one"
			break
		}
		m.closeDiffView()
		return m.diffReviewCommand("send"), true
	}
	return nil, true
}

// dvMark marks or unmarks the file as reviewed.
func (m *model) dvMark() {
	v := m.dv.view
	f, b := v.current()
	if b == nil {
		return
	}
	key := dvKey(v.from, f.path)
	if _, ok := m.dv.reviewed[key]; ok {
		delete(m.dv.reviewed, key)
		return
	}
	if m.dv.reviewed == nil {
		m.dv.reviewed = map[string]string{}
	}
	m.dv.reviewed[key] = b.hash
}

// move steps the cursor by n rows.
func (v *diffView) move(n int) { v.cur = max(min(v.cur+n, len(v.rows)-1), 0) }

// keepLine rebuilds the rows with the cursor left on the line it was on.
func (v *diffView) keepLine(rebuild func()) {
	var was dvRow
	if v.cur < len(v.rows) {
		was = v.rows[v.cur]
	}
	v.rows = nil
	rebuild()
	for i, r := range v.rows {
		// Split and unified keep a line on different sides of a row.
		if r.hunk == was.hunk && r.kind == was.kind && (r.left == was.first() || r.right == was.first()) {
			v.cur = i
			return
		}
	}
	v.move(0)
}

// changedRow is the first changed line of the hunk whose header is row i.
func (v *diffView) changedRow(i int) int {
	_, b := v.current()
	for j := i + 1; j < len(v.rows) && v.rows[j].kind != dvHead; j++ {
		if r := v.rows[j]; r.kind == dvCode && b.hunks[r.hunk].lines[r.first()].kind != ' ' {
			return j
		}
	}
	return i
}

// hunkStep moves to the next or previous hunk, reporting whether there
// was one in this file.
func (v *diffView) hunkStep(d int) bool {
	var heads []int
	for i, r := range v.rows {
		if r.kind == dvHead {
			heads = append(heads, i)
		}
	}
	if d < 0 {
		slices.Reverse(heads)
	}
	for _, h := range heads {
		if to := v.changedRow(h); d > 0 && to > v.cur || d < 0 && to < v.cur {
			v.cur = to
			v.off = min(v.off, h)
			return true
		}
	}
	return false
}

// land applies a pending jump once the file's rows exist.
func (v *diffView) land() {
	if v.jump != 0 {
		v.rows = nil // built on the next draw, then jumped
	}
}

// diffViewMouse scrolls with the wheel, and a click picks a file or puts
// the cursor on a line.
func (m *model) diffViewMouse(msg tea.MouseMsg) tea.Cmd {
	v := m.dv.view
	if v.loading || v.help || msg.Action != tea.MouseActionPress {
		return nil
	}
	m.dvRows()
	listW, row := m.dvListWidth(), msg.Y-1 // the title is row 0
	onList := msg.X < listW
	d := 0
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		d = -3
	case tea.MouseButtonWheelDown:
		d = 3
	case tea.MouseButtonLeft:
		if row < 0 || row >= m.dvBodyHeight() {
			return nil
		}
		if onList {
			if i := v.listTop + row; i < len(v.files) && i != v.file {
				return m.dvShow(i, 1)
			}
		} else if i := v.off + row; i < len(v.rows) {
			v.cur = i
		}
		return nil
	default:
		return nil
	}
	if onList {
		return m.dvShow(max(min(v.file+d/3, len(v.files)-1), 0), 1)
	}
	page := m.dvBodyHeight()
	v.off = max(min(v.off+d, len(v.rows)-page), 0)
	v.cur = max(min(v.cur, v.off+page-1), v.off)
	v.move(0)
	return nil
}
