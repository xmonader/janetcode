package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// A stash puts the draft aside to send something else first. The drafts
// are kept in this process only: one may hold a secret, so none is written
// to disk.

// keyStash puts what is typed on the stash, or on an empty prompt takes
// the newest one back.
func (m *model) keyStash(tea.KeyMsg) (tea.Cmd, bool) {
	key := m.keys.First(keymap.Stash)
	switch n := len(m.stash); {
	case m.input.Value() != "":
		m.stash = append(m.stash, m.input.Value())
		m.input.Reset()
		m.hist.leave()
		m.status = joinKept(" · ", fmt.Sprintf("stashed (%d)", n+1), keyed(key, "%s on an empty prompt brings it back"), "/stash lists")
		m.layout()
	case n > 0:
		m.unstash(n - 1)
	default:
		m.status = "nothing stashed"
	}
	m.refresh(false)
	return nil, true
}

// unstash moves draft i from the stash into the composer.
func (m *model) unstash(i int) {
	text := m.stash[i]
	m.stash = slices.Delete(m.stash, i, i+1)
	m.hist.leave()
	m.setInput(text)
	m.status = ""
	if len(m.stash) > 0 {
		m.status = fmt.Sprintf("%d still stashed", len(m.stash))
	}
}

// stashRows lists the drafts newest first; a row's name is its index.
func (m *model) stashRows() []row {
	rows := make([]row, 0, len(m.stash))
	for i := len(m.stash) - 1; i >= 0; i-- {
		text := strings.Join(strings.Fields(sanitize(m.stash[i])), " ")
		size := textfmt.Plural(strings.Count(m.inflatePastes(m.stash[i]), "\n")+1, "line")
		rows = append(rows, row{name: strconv.Itoa(i), key: text, cells: []string{size, textfmt.Clip(text, 60)}})
	}
	return rows
}

// cmdStash is /stash: the picker over the drafts, to take one back or
// drop it.
func (m *model) cmdStash(string, []string) (tea.Cmd, bool) {
	if len(m.stash) == 0 {
		m.status = joinKept(" · ", "nothing stashed", keyed(m.keys.First(keymap.Stash), "%s stashes what you have typed"))
		return nil, false
	}
	index := func(r row) int {
		i, _ := strconv.Atoi(r.name)
		return i
	}
	p := &picker{title: "Stashed drafts", rows: m.stashRows()}
	p.choose = func(r row, _ string) tea.Cmd {
		m.unstash(index(r))
		return nil
	}
	p.refuse = func(row) string { return "" }
	p.remove = func(r row) error {
		i := index(r)
		m.stash = slices.Delete(m.stash, i, i+1)
		p.rows = m.stashRows()
		return nil
	}
	return m.openPicker(p), true
}
