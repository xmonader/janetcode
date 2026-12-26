package webui

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/gitx"
)

// This file is the web page's side of the comments on the diff (see
// agent/diffcomment.go, which keeps them): what a /diff sheet needs to be
// clicked on, the drafts the status carries, and the routes a click takes.

// diffSheet marks a /diff sheet as one to comment on. Prefix is where the
// session's directory sits in the repository: git names files from the
// top, a comment from the session's directory.
type diffSheet struct {
	Diff bool `json:"diff"`
	// View is a sheet drawn as a diff that takes no comments: its line
	// numbers are not those of the diff against HEAD.
	View   bool   `json:"view,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	// Files is what each file header's copy and open buttons act on.
	Files map[string]*fileRef `json:"files,omitempty"`
	// Fold is why a file starts folded, by its place in the patch.
	Fold map[int]string `json:"fold,omitempty"`
}

func (s *server) diffSheetEntry(path string) {
	body := strings.TrimRight(s.diffText(path), "\n")
	prefix, err := gitx.RunBytes(s.life, s.cwd(), nil, "rev-parse", "--show-prefix")
	var data any
	if err == nil {
		sheet := diffSheet{Diff: true, Prefix: strings.TrimSpace(string(prefix))}
		if top, err := gitx.RunBytes(s.life, s.cwd(), nil, "rev-parse", "--show-toplevel"); err == nil {
			sheet.Files = s.diffFiles(strings.TrimSpace(string(top)), body)
			read := strings.TrimSpace(string(top))
			if _, remote := s.remoteRoot(); remote {
				read = "" // the files are not on this machine
			}
			sheet.Fold = foldReasons(read, body)
		}
		data = sheet
	}
	s.add(entry{Kind: "sheet", Name: "diff", Text: body, Data: data})
}

// patchSheet shows a comparison of two states, drawn file by file like
// /diff's sheet but not to comment on.
func (s *server) patchSheet(title, body string) {
	body = strings.TrimRight(body, "\n")
	s.add(entry{Kind: "sheet", Name: title, Text: body, Data: diffSheet{View: true, Fold: foldReasons("", body)}})
}

// draftView is one comment not yet sent. N is its /diff comments number.
type draftView struct {
	N    int    `json:"n"`
	Ref  string `json:"ref"`
	Path string `json:"path"`
	From int    `json:"from,omitempty"`
	To   int    `json:"to,omitempty"`
	Text string `json:"text"`
}

// refreshDraftsLocked copies the agent's drafts to where the status reads
// them, and tells the pages. Called with diffMu held, after anything that
// may have changed them.
func (s *server) refreshDraftsLocked() {
	var views []draftView
	for i, c := range s.opts.Agent.DiffComments() {
		views = append(views, draftView{N: i + 1, Ref: c.Ref(), Path: c.Path, From: c.From, To: c.To, Text: c.Text})
	}
	s.mu.Lock()
	s.drafts = views
	s.mu.Unlock()
	s.emitStatus()
}

// diffClick is one click on the page.
type diffClick struct {
	Action string `json:"action"` // add, drop, send or discard
	// add: the line clicked, as it was shown (with its +, - or space).
	Path string `json:"path"`
	Line int    `json:"line"`
	Seen string `json:"seen"`
	Text string `json:"text"`
	// drop: the draft's number, and its ref and text to be sure of it.
	N   int    `json:"n"`
	Ref string `json:"ref"`
}

// diffCommentAPI is POST /api/diffcomment. It changes the session, so the
// control lease covers it (see isMutation).
func (s *server) diffCommentAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body diffClick
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if s.opts.Agent == nil {
		http.Error(w, "no session", http.StatusConflict)
		return
	}
	var (
		status  int
		refused string
	)
	switch body.Action {
	case "add":
		status, refused = s.addDraft(body)
	case "drop":
		status, refused = s.dropDraft(body)
	case "discard":
		s.diffReview("drop all")
	case "send":
		if !s.connected() {
			s.emit(envelope{Type: "connect"})
			status, refused = http.StatusConflict, "not connected to a provider yet"
			break
		}
		s.diffReview("send")
	default:
		status, refused = http.StatusBadRequest, `action must be "add", "drop", "send" or "discard"`
	}
	if refused != "" {
		http.Error(w, refused, status)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

// addDraft stores a comment through /diff comment, and takes it back when
// the diff no longer shows at that number the line that was clicked: the
// sheet is a picture of the tree as it was.
func (s *server) addDraft(c diffClick) (int, string) {
	text := strings.TrimSpace(c.Text)
	switch {
	case text == "":
		return http.StatusBadRequest, "a comment needs something to say"
	case c.Line < 1 || c.Path == "" || strings.ContainsAny(c.Path, " \t\r\n"):
		return http.StatusBadRequest, "that line cannot be commented on"
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	res, err := s.opts.Agent.DiffCommand(s.life, "comment "+c.Path+":"+strconv.Itoa(c.Line)+" "+text, false)
	switch {
	case err != nil:
		return http.StatusInternalServerError, err.Error()
	case res.Error != "":
		return http.StatusConflict, res.Error
	}
	all := s.opts.Agent.DiffComments()
	if !slices.Contains(strings.Split(all[len(all)-1].Quote, "\n"), c.Seen) {
		_, _ = s.opts.Agent.DiffCommand(s.life, "drop "+strconv.Itoa(len(all)), false)
		return http.StatusConflict, "the file changed since this diff was shown: run /diff again"
	}
	s.refreshDraftsLocked()
	return 0, ""
}

func (s *server) dropDraft(c diffClick) (int, string) {
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	all := s.opts.Agent.DiffComments()
	if c.N < 1 || c.N > len(all) || all[c.N-1].Ref() != c.Ref || all[c.N-1].Text != c.Text {
		s.refreshDraftsLocked()
		return http.StatusConflict, "that comment is no longer waiting"
	}
	_, _ = s.opts.Agent.DiffCommand(s.life, "drop "+strconv.Itoa(c.N), false)
	s.refreshDraftsLocked()
	return 0, ""
}
