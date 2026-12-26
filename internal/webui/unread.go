// Live sessions that finished while nobody was looking. Each process counts
// the turns that ended in it; the front, which owns the list, remembers for
// each session the count a visible page last showed. More than that is
// unread. Both live in memory: a restart starts every session at nothing
// ended, so nothing is unread.
package webui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// How the last turn that ended did, as the list says it.
const (
	endedFinished = "finished"
	endedFailed   = "failed"
)

// turnEnded counts a turn after which the session stays idle. finish calls
// it only when nothing carries on: a queued message or a goal round means
// the session is still working. A turn the user stopped is not news.
func (s *server) turnEnded(err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.mu.Lock()
	s.turns++
	s.ended = endedFinished
	if err != nil {
		s.ended = endedFailed
	}
	s.mu.Unlock()
	// The page on screen learns the count from this, and says it has
	// shown it.
	s.emitStatus()
}

// forgetEnded drops the news of a conversation the server has left. The
// count stays: what was seen of it is compared against it.
func (s *server) forgetEnded() {
	s.mu.Lock()
	s.ended = ""
	s.mu.Unlock()
}

// unread is how the turn not yet seen ended, "" when there is none.
func unread(st liveStatus, seen int) string {
	if st.State == liveStopped || st.Turns <= seen {
		return ""
	}
	return st.Ended
}

// seenMark says a visible page showed session N up to its turn Turns.
type seenMark struct {
	N     int `json:"n"`
	Turns int `json:"turns"`
}

// liveSeenAPI is POST /api/live/seen on the front, {"seen":[{"n":0,
// "turns":3}]}: one mark from the page showing a session, several for
// "mark all read". A mark names the count its page was shown, so a turn that
// ended since stays unread. It changes nothing in a session and so needs no
// control lease, but a client that is watching may not send it.
func (s *server) liveSeenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.controlView(clientID(r)).You == "observer" {
		http.Error(w, "an observer cannot mark sessions read", http.StatusForbidden)
		return
	}
	var body struct {
		Seen []seenMark `json:"seen"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	unknown := false
	for _, m := range body.Seen {
		if !s.markSeen(r.Context(), m) {
			unknown = true
		}
	}
	if unknown {
		http.Error(w, "no such live session", http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

// markSeen is false when there is no session m.N. What is seen only grows,
// and never past the turns the session has ended.
func (s *server) markSeen(ctx context.Context, m seenMark) bool {
	if m.N == 0 {
		turns := s.liveSelf().Turns
		s.live.mu.Lock()
		defer s.live.mu.Unlock()
		s.live.selfSeen = max(s.live.selfSeen, min(m.Turns, turns))
		return true
	}
	s.live.mu.Lock()
	c := s.live.children[m.N]
	var addr, token string
	behind := false
	if c != nil {
		addr, token, behind = c.addr, c.token, m.Turns > c.status.Turns
	}
	s.live.mu.Unlock()
	if c == nil {
		return false
	}
	// The child's page hears of a turn before the list here does.
	if behind && addr != "" {
		if st, err := askChild(ctx, addr, token); err == nil {
			s.heard(c, st)
		}
	}
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	c.seen = max(c.seen, min(m.Turns, c.status.Turns))
	return true
}
