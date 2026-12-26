package webui

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/textfmt"
)

// This file is the queue as the page sees and changes it. Every entry has
// an id of its own, so an action on one that has since started is refused
// rather than landing on whatever moved into its place.

// queuedItem is one prompt, or setting (see settingMark), waiting for the
// running turn to end. n is unique for the life of the server.
type queuedItem struct {
	n    int
	text string
	// own marks a prompt from the composer: one that starts like a command
	// (a paste did that) can be edited, since the page sends it back as a
	// prompt. A guest's cannot.
	own bool
}

func (s *server) newQueuedLocked(text string) queuedItem {
	s.queueSeq++
	return queuedItem{n: s.queueSeq, text: text}
}

func (s *server) enqueueLocked(text string) {
	s.queued = append(s.queued, s.newQueuedLocked(text))
}

// queueView is a waiting entry as the status carries it. Text is clipped:
// the status goes out twice a second, and an edit is answered with the
// whole of it.
type queueView struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Setting bool   `json:"setting,omitempty"`
	// Editable is false for what the composer would not send back as the
	// same thing: a setting, and a plain prompt (a guest's, say) that
	// starts like a command or a shell line.
	Editable bool `json:"editable,omitempty"`
}

const queuePreview = 300

// queueID carries the run, so a page that outlived a server cannot name
// an entry of the next one, whose numbers start again.
func (s *server) queueID(n int) string { return s.run + "-" + strconv.Itoa(n) }

func (q queuedItem) editable() bool {
	if strings.HasPrefix(q.text, settingMark) {
		return false
	}
	return q.own || !strings.HasPrefix(q.text, "/") && !strings.HasPrefix(q.text, "!")
}

func (s *server) queueViews(items []queuedItem) []queueView {
	var out []queueView
	for _, q := range items {
		text, setting := strings.CutPrefix(q.text, settingMark)
		if r := []rune(text); len(r) > queuePreview {
			text = string(r[:queuePreview]) + "…"
		}
		out = append(out, queueView{ID: s.queueID(q.n), Text: text, Setting: setting, Editable: q.editable()})
	}
	return out
}

// queueAPI is POST /api/queue {"id", "action": "edit"|"delete"|"up"|
// "down"|"send"}. It changes the session, so the control lease covers it
// as it covers a prompt (see isMutation).
func (s *server) queueAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	text, status, refused := s.changeQueue(body.ID, body.Action)
	if refused != "" {
		http.Error(w, refused, status)
		return
	}
	if body.Action == "send" {
		s.opts.Agent.Steer(text)
		s.emit(envelope{Type: "notice", Notice: "steering: " + textfmt.OneLine(text)})
	}
	s.emitStatus()
	out := map[string]string{"ok": "1"}
	if body.Action == "edit" {
		out["text"] = text
	}
	writeJSON(w, out)
}

// changeQueue does the queue's half of an action under the lock a turn
// takes its next prompt under, and returns the entry's text.
func (s *server) changeQueue(id, action string) (text string, status int, refused string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.queued, func(q queuedItem) bool { return s.queueID(q.n) == id })
	if i < 0 {
		return "", http.StatusConflict, "that message is no longer waiting: it has started or was removed"
	}
	text = s.queued[i].text
	switch action {
	case "up", "down":
		j := i - 1
		if action == "down" {
			j = i + 1
		}
		if j >= 0 && j < len(s.queued) {
			s.queued[i], s.queued[j] = s.queued[j], s.queued[i]
		}
		return text, 0, ""
	case "edit":
		if !s.queued[i].editable() {
			return "", http.StatusConflict, "this entry cannot be edited: delete it and type it again"
		}
	case "send":
		if strings.HasPrefix(text, settingMark) {
			return "", http.StatusConflict, "a setting cannot steer a turn: it applies when the turn ends"
		}
		if !s.running || s.opts.Agent == nil {
			return "", http.StatusConflict, "nothing is running"
		}
	case "delete":
	default:
		return "", http.StatusBadRequest, `action must be "edit", "delete", "up", "down" or "send"`
	}
	s.queued = slices.Delete(s.queued, i, i+1)
	return text, 0, ""
}
