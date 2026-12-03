package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// sessionTextLimit caps how much of each conversation the session picker
// keeps to search. The opening of a conversation is what names it, and
// the cap keeps a directory of a few hundred long sessions to a few
// megabytes held and scanned per keystroke.
const sessionTextLimit = 32 << 10

// sessionPicker is the state behind the /resume list: the sessions it
// lists and, once someone searches, what was said in each of them.
type sessionPicker struct {
	m     *model
	p     *picker
	dir   string
	cur   string
	infos []session.Info
	nodes []session.Node
	// lower is each session's conversation text lowercased, for matching;
	// text is the same as written, for the snippet. Both are nil until
	// the background read the first search starts has come back, and the
	// search matches titles and ids alone until then.
	text, lower map[string]string
	loading     bool
}

// sessionTextMsg carries what was said in each session back from the
// background read to the picker that asked for it.
type sessionTextMsg struct {
	sp          *sessionPicker
	text, lower map[string]string
}

// openSessionPicker lists the sessions recorded for this directory in a
// searchable list, with the title, how long ago it was touched and how
// many messages it holds. Forks are indented under the session they were
// copied from (see session.Lineage), so the list shows where a
// conversation came from; searching keeps a match's parents for that
// same reason, and looks in what was said as well as the titles.
// /resume <n|id> still works without it.
func (m *model) openSessionPicker() tea.Cmd {
	dir := dirOf(m.opts.Session)
	infos, err := session.List(dir, m.opts.Cwd)
	if err != nil {
		m.transcript.errorf("list sessions: %v", err)
		m.refresh(false)
		return nil
	}
	cur := m.opts.Session.Meta.ID
	// A session with nothing in it is not worth reopening; this one is
	// listed, marked, so its own forks hang under it rather than reading
	// as forks of something that is not here.
	var keep []session.Info
	for _, in := range infos {
		if in.Messages > 0 || in.Meta.ID == cur {
			keep = append(keep, in)
		}
	}
	sp := &sessionPicker{m: m, dir: dir, cur: cur, infos: keep}
	sp.p = &picker{
		title:    "Reopen a session",
		hint:     "newest first, forks under their parent · type to search titles and what was said",
		freeText: true,
		filter:   sp.filter,
		search:   sp.load,
		detail:   sp.detail,
		choose:   sp.choose,
		rename:   sp.rename,
		titleOf:  sp.titleOf,
		remove:   sp.remove,
		refuse:   sp.refuse,
	}
	sp.build()
	if rows := sp.p.rows; len(rows) == 0 || (len(rows) == 1 && rows[0].name == cur) {
		m.transcript.info("no earlier sessions in " + shortPath(m.opts.Cwd))
		m.refresh(false)
		return nil
	}
	return m.openPicker(sp.p)
}

// build lays the listed sessions out as a lineage and makes their rows.
func (sp *sessionPicker) build() {
	sp.nodes = session.Lineage(sp.infos, sp.cur)
	rows := make([]row, 0, len(sp.nodes))
	for _, n := range sp.nodes {
		in := n.Info
		tag := n.Mark()
		if note := n.Note(); note != "" {
			tag = note
		}
		rows = append(rows, row{
			key:   n.SearchKey(),
			cells: []string{in.Meta.ID, textfmt.Age(time.Since(in.Updated)), textfmt.Plural(in.Messages, "msg"), n.Prefix() + in.Label()},
			tag:   tag,
			name:  in.Meta.ID,
		})
	}
	sp.p.rows = rows
}

// load starts reading what was said in every listed session, once, off
// the event loop: a few hundred session files take long enough to parse
// that doing it on a keystroke would freeze the list.
func (sp *sessionPicker) load() {
	if sp.loading || sp.text != nil {
		return
	}
	sp.loading = true
	ids := make([]string, len(sp.infos))
	for i, in := range sp.infos {
		ids[i] = in.Meta.ID
	}
	send, dir := sp.m.send, sp.dir
	go func() {
		text := session.ConversationTexts(dir, ids, sessionTextLimit)
		lower := make(map[string]string, len(text))
		for id, t := range text {
			lower[id] = strings.ToLower(t)
		}
		send(sessionTextMsg{sp: sp, text: text, lower: lower})
	}()
}

// loaded takes the background read's result.
func (sp *sessionPicker) loaded(msg sessionTextMsg) {
	sp.text, sp.lower, sp.loading = msg.text, msg.lower, false
}

// titleHas is whether the row's own text (id and label) has word.
func titleHas(n session.Node, word string) bool {
	return strings.Contains(strings.ToLower(n.SearchKey()), word)
}

// saidHas is whether what was said in the session has word; always false
// before the conversation text has loaded.
func (sp *sessionPicker) saidHas(id, word string) bool {
	return strings.Contains(sp.lower[id], word)
}

// filter keeps the sessions matching every word, in the title, id or what
// was said, with their parents (see session.FilterLineageBy). A session
// that matched only on what was said is tagged so, since its row alone
// does not show why it is there.
func (sp *sessionPicker) filter(rs []row, query string) []row {
	kept := session.FilterLineageBy(sp.nodes, query, func(n session.Node, w string) bool {
		return titleHas(n, w) || sp.saidHas(n.Info.Meta.ID, w)
	})
	words := strings.Fields(strings.ToLower(query))
	type how struct{ context, said bool }
	keep := make(map[string]how, len(kept))
	for _, n := range kept {
		h := how{context: n.Context}
		for _, w := range words {
			if !titleHas(n, w) {
				h.said = true
				break
			}
		}
		keep[n.Info.Meta.ID] = h
	}
	var out []row
	for _, r := range rs {
		h, ok := keep[r.name]
		if !ok {
			continue
		}
		if r.tag == "" {
			switch {
			case h.context:
				r.tag = "parent of a match"
			case h.said:
				r.tag = "in conversation"
			}
		}
		out = append(out, r)
	}
	return out
}

// detail is the line under the list for the highlighted session (the
// zero row when nothing matches, which still says a search is going): the
// stretch of conversation the search matched, when the row does not show
// the match itself.
func (sp *sessionPicker) detail(r row) string {
	words := strings.Fields(strings.ToLower(sp.p.field.Value()))
	if len(words) == 0 {
		return ""
	}
	if sp.loading {
		return "also searching what was said…"
	}
	var n session.Node
	for _, x := range sp.nodes {
		if x.Info.Meta.ID == r.name {
			n = x
			break
		}
	}
	for _, w := range words {
		if titleHas(n, w) || !sp.saidHas(r.name, w) {
			continue
		}
		if s := session.Snippet(sp.text[r.name], w); s != "" {
			return "said: " + sanitize(s)
		}
	}
	return ""
}

// info is the listed session id, and whether it is listed.
func (sp *sessionPicker) info(id string) (*session.Info, bool) {
	for i := range sp.infos {
		if sp.infos[i].Meta.ID == id {
			return &sp.infos[i], true
		}
	}
	return nil, false
}

// titleOf is what the rename field starts with: the title, or the first
// thing asked when there is none, so a rename is usually an edit.
func (sp *sessionPicker) titleOf(r row) string {
	in, ok := sp.info(r.name)
	if !ok {
		return ""
	}
	if t := session.CleanTitle(in.Meta.Title); t != "" {
		return t
	}
	return in.Preview
}

// rename stores a new title for the highlighted session and redraws the
// list with it. The session being run is renamed through its own handle,
// as /title does, so its in-memory metadata and the file agree; any
// other is rewritten on disk by id, which refuses one another janetcode
// has open.
func (sp *sessionPicker) rename(r row, title string) error {
	in, ok := sp.info(r.name)
	if !ok {
		return fmt.Errorf("session %s is no longer listed", r.name)
	}
	if r.name == sp.cur {
		sp.m.titleGen++ // a pending generated title must not overwrite this
		if err := sp.m.opts.Session.SetTitle(title); err != nil {
			return err
		}
	} else if err := session.ModifyMeta(sp.dir, r.name, func(meta *session.Meta) { meta.Title = title }); err != nil {
		return err
	}
	in.Meta.Title = title
	sp.build()
	return nil
}

// refuse says why the highlighted session cannot be deleted: it is the
// one being run, another janetcode has it open, or a background run is
// still writing to it. "" when it can go.
func (sp *sessionPicker) refuse(r row) string {
	if r.name == sp.cur {
		return "this is the session you are in; /clear or /resume another before deleting it"
	}
	if err := session.InUse(sp.dir, r.name); err != nil {
		return "cannot delete: " + err.Error()
	}
	return ""
}

// remove deletes the highlighted session with its sidecar files (see
// session.Delete, which checks again that nothing took it since the
// question was asked) and drops it from the list. Its forks stay, now
// noted as forks of something not listed.
func (sp *sessionPicker) remove(r row) error {
	if err := session.Delete(sp.dir, r.name); err != nil {
		return err
	}
	for i := range sp.infos {
		if sp.infos[i].Meta.ID == r.name {
			sp.infos = append(sp.infos[:i], sp.infos[i+1:]...)
			break
		}
	}
	delete(sp.text, r.name)
	delete(sp.lower, r.name)
	sp.build()
	return nil
}

// choose resumes the highlighted session, or the id typed when nothing
// matched.
func (sp *sessionPicker) choose(r row, typed string) tea.Cmd {
	m := sp.m
	id := r.name
	if id == "" {
		id = typed
	}
	if id == sp.cur {
		m.note("already in this session")
		m.refresh(false)
		return nil
	}
	m.resume(id)
	m.refresh(false)
	return nil
}
