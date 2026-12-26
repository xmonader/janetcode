package tui

// What /diff view does beyond looking: c, a comment through the /diff
// comment backend, and x, one hunk reverted the way /diff revert does it.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

// projectPath is f's path as /diff comment takes it, from the project
// directory; false for a file outside it.
func (v *diffView) projectPath(f dvFile) (string, bool) {
	return strings.CutPrefix(f.path, v.sub)
}

// dvComments are the unsent comments on f.
func (m *model) dvComments(f dvFile) []agent.DiffComment {
	path, ok := m.dv.view.projectPath(f)
	// Their line numbers are the diff against HEAD's.
	ok = ok && m.dv.view.base == ""
	var out []agent.DiffComment
	for _, c := range m.opts.Agent.DiffComments() {
		if ok && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func dvCommentKey(c agent.DiffComment) string { return c.Ref() + "\x00" + c.Quote }

// dvLine is the new-side line a comment on row r names. A removed line has
// none of its own: the line after it stands for it, or the one before when
// the removal ends the hunk.
func dvLine(h dvHunk, r dvRow) int {
	j := r.right
	if j < 0 {
		j = r.left
	}
	new := h.new
	if h.lines[j].kind != '-' {
		return new[j]
	}
	for _, l := range h.lines[j:] {
		if l.kind != '-' && !l.marker() {
			return new[j]
		}
	}
	for k := j; k >= 0; k-- {
		if l := h.lines[k]; l.kind != '-' && !l.marker() {
			return new[k]
		}
	}
	return max(new[j], 1)
}

// dvStartComment opens the comment field for the line under the cursor.
func (m *model) dvStartComment() {
	v := m.dv.view
	f, b := v.current()
	if b == nil {
		return
	}
	path, ok := v.projectPath(f)
	if !ok {
		v.note = "outside the project directory: /diff comment cannot name it"
		return
	}
	c := agent.DiffComment{Path: path}
	if f.status != 'D' { // a deleted file is commented on as a whole
		if v.cur >= len(v.rows) || v.rows[v.cur].kind != dvCode {
			v.note = "move to a line of the diff to comment on it"
			return
		}
		r := v.rows[v.cur]
		h := b.hunks[r.hunk]
		if h.lines[r.first()].marker() {
			v.note = "move to a line of the diff to comment on it"
			return
		}
		c.From = dvLine(h, r)
		c.To = c.From
	}
	field := textinput.New()
	field.Prompt = "› "
	field.CharLimit = 2000
	field.Focus()
	v.writing = &dvWriting{comment: c, hash: b.hash, field: field}
}

// dvWriteKey types into the comment field.
func (m *model) dvWriteKey(msg tea.KeyMsg) tea.Cmd {
	v := m.dv.view
	w := v.writing
	switch keyName(msg) {
	case "esc", "ctrl+c":
		v.writing = nil
	case "enter":
		v.writing = nil
		w.comment.Text = strings.TrimSpace(w.field.Value())
		if w.comment.Text != "" {
			return m.dvCommentCmd(*w)
		}
	default:
		var cmd tea.Cmd
		w.field, cmd = w.field.Update(msg)
		return cmd
	}
	return nil
}

// dvCommentCmd quotes the diff for a comment off the UI goroutine. A diff
// that changed since it was drawn is refused: the line number would name
// something the user has not read.
func (m *model) dvCommentCmd(w dvWriting) tea.Cmd {
	v := m.dv.view
	f, _ := v.current()
	life, ag, top, from := m.life, m.opts.Agent, v.top, v.from
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, gitTimeout)
		defer cancel()
		msg := dvCommentMsg{path: f.path, typed: w.comment}
		if b, err := dvLoad(ctx, top, from, f); err != nil || b.hash != w.hash {
			msg.err = errors.New("the diff changed since it was read: r reads it again")
			return msg
		}
		msg.comment, msg.err = ag.QuoteDiffComment(ctx, w.comment)
		return msg
	}
}

type dvCommentMsg struct {
	path           string
	typed, comment agent.DiffComment
	err            error
}

func (msg dvCommentMsg) apply(m *model) tea.Cmd {
	said := ""
	if msg.err != nil {
		// The words are kept where ↑ brings them back.
		m.hist.remember("/diff comment " + msg.typed.Ref() + " " + msg.typed.Text)
		said = msg.err.Error()
	} else {
		said = m.opts.Agent.AddDiffComment(msg.comment)
	}
	v := m.dv.view
	if v == nil {
		m.note(said)
		m.refresh(false)
		return nil
	}
	v.note = clean(said)
	v.keepLine(m.dvRows)
	return nil
}

// dvAskRevert asks before x reverts the hunk under the cursor.
func (m *model) dvAskRevert() {
	v := m.dv.view
	f, b := v.current()
	if b == nil || v.cur >= len(v.rows) || v.rows[v.cur].hunk < 0 {
		v.note = "move to a hunk to revert it"
		return
	}
	if f.status == '?' {
		v.note = "untracked: there is nothing to revert it to (delete it, or /undo)"
		return
	}
	if b.cut {
		v.note = "only the start of this diff was read: /diff revert " + clean(f.path) + ":<n> reverts a hunk"
		return
	}
	i := v.rows[v.cur].hunk
	v.confirm = &dvRevert{file: f, hunk: b.hunks[i], n: i + 1}
}

// dvRevertCmd reverts the hunk that was on screen. /diff revert works on
// the unstaged diff, so the hunk is found there by what it says: one that
// is partly staged, or no longer in the file, is left alone.
func (m *model) dvRevertCmd(r dvRevert) tea.Cmd {
	life, top := m.life, m.dv.view.top
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, gitTimeout)
		defer cancel()
		_, _, err := revertOneHunk(ctx, top, r.file.path, func(hunks []string) (int, error) {
			for i, h := range hunks {
				if sameHunk(h, r.hunk) {
					return i, nil
				}
			}
			return 0, errors.New("that hunk is not among the unstaged changes (staged, or edited since): r reads the diff again")
		})
		return dvRevertMsg{revert: r, err: err}
	}
}

// sameHunk reports whether patch hunk raw makes the change h shows, at the
// same place in the work tree.
func sameHunk(raw string, h dvHunk) bool {
	_, a, _ := strings.Cut(raw, "\n")
	_, b, _ := strings.Cut(h.raw, "\n")
	_, n, ok := parseHunkHeader(firstLineOf(raw))
	return ok && n == h.newStart && strings.TrimSuffix(a, "\n") == strings.TrimSuffix(b, "\n")
}

type dvRevertMsg struct {
	revert dvRevert
	err    error
}

func (msg dvRevertMsg) apply(m *model) tea.Cmd {
	v := m.dv.view
	if msg.err != nil {
		if v != nil {
			v.note = clean(msg.err.Error())
		} else {
			m.transcript.errorf("%v", msg.err)
			m.refresh(false)
		}
		return nil
	}
	said := fmt.Sprintf("reverted hunk %d of %s", msg.revert.n, clean(msg.revert.file.path))
	m.note(said)
	m.rebaselineAI() // what it wrote is not the user writing a comment
	dirty := m.checkDirty()
	if v == nil {
		m.refresh(false)
		return dirty
	}
	v.note = said
	return tea.Batch(dirty, m.dvList())
}
