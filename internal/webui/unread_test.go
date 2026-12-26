package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// selfRow is the main session as client's list shows it.
func (e *ctlEnv) selfRow(client string) liveStatus {
	e.t.Helper()
	code, out, _ := e.call(client, "GET", "/api/live", "")
	var got struct{ Sessions []liveStatus }
	if code != http.StatusOK || json.Unmarshal([]byte(out), &got) != nil || len(got.Sessions) == 0 {
		e.t.Fatalf("list = %d %s", code, out)
	}
	return got.Sessions[0]
}

func (e *ctlEnv) seen(client, body string) int {
	e.t.Helper()
	code, _, _ := e.call(client, "POST", "/api/live/seen", body)
	return code
}

func (e *ctlEnv) turns() int {
	e.s.mu.Lock()
	defer e.s.mu.Unlock()
	return e.s.turns
}

func TestUnreadUntilSeenAndOnlyAsFarAsSeen(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	if st := e.selfRow("owner"); st.Unread != "" {
		t.Fatalf("a new session = %+v", st)
	}
	e.prompt("owner", "one")
	waitFor(t, func() bool { return e.turns() == 1 })
	if st := e.selfRow("owner"); st.Unread != endedFinished || st.Turns != 1 {
		t.Fatalf("after a turn = %+v", st)
	}
	if code := e.seen("owner", `{"seen":[{"n":0,"turns":1}]}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if st := e.selfRow("owner"); st.Unread != "" {
		t.Fatalf("once seen = %+v", st)
	}
	// Another finishes; a mark from before it arrives late and does not
	// cover it.
	e.prompt("owner", "two")
	waitFor(t, func() bool { return e.turns() == 2 })
	e.seen("owner", `{"seen":[{"n":0,"turns":1}]}`)
	if st := e.selfRow("owner"); st.Unread != endedFinished {
		t.Fatalf("a late mark hid a newer turn: %+v", st)
	}
	// A mark cannot reach into turns that have not ended.
	e.seen("owner", `{"seen":[{"n":0,"turns":99}]}`)
	e.prompt("owner", "three")
	waitFor(t, func() bool { return e.turns() == 3 })
	if st := e.selfRow("owner"); st.Unread != endedFinished {
		t.Fatalf("a mark ran ahead: %+v", st)
	}
}

// A queued message and a goal round keep the session working: only the end
// of the whole chain is news.
func TestUnreadCountsOnlyWhereTheWorkStops(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	e.prompt("owner", "queued")
	e.prov.open()
	waitFor(t, func() bool { running, n := e.s.busyQueued(); return !running && n == 0 && e.turns() > 0 })
	if got := e.turns(); got != 1 {
		t.Errorf("a turn and its queued message ended %d times", got)
	}

	if _, warn := e.s.opts.Agent.CreateGoal("ship it", 3); len(warn) > 0 {
		t.Log(warn)
	}
	e.prompt("owner", "start on the goal")
	waitFor(t, func() bool { running, _ := e.s.busyQueued(); return !running && e.turns() > 1 })
	if got := e.turns(); got != 2 {
		t.Errorf("a goal of several rounds ended %d times in all, want 2", got)
	}
	e.prov.mu.Lock()
	defer e.prov.mu.Unlock()
	if n := strings.Count(strings.Join(e.prov.seen, "\n"), "This is round "); n < 2 {
		t.Fatalf("only %d goal rounds ran", n)
	}
}

func TestUnreadFailedStoppedAndLeft(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.s.finish(errors.New("usage limit reached"))
	if st := e.selfRow("owner"); st.Unread != endedFailed {
		t.Fatalf("a failed turn = %+v", st)
	}
	e.s.finish(context.Canceled)
	if got := e.turns(); got != 1 {
		t.Errorf("Stop counted as news: %d", got)
	}
	// Leaving the conversation drops its news.
	e.s.setSession(e.sess)
	if st := e.selfRow("owner"); st.Unread != "" {
		t.Errorf("after a switch = %+v", st)
	}
}

func TestUnreadMarkIsTheOwnersAlone(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prompt("owner", "one")
	waitFor(t, func() bool { return e.turns() == 1 })
	defer e.s.ctl.Watch("watcher")()
	const all = `{"seen":[{"n":0,"turns":1}]}`
	if code := e.seen("watcher", all); code != http.StatusForbidden {
		t.Errorf("a watcher marking = %d", code)
	}
	if st := e.selfRow("watcher"); st.Unread != "" || st.Turns != 0 || st.Ended != "" {
		t.Errorf("a watcher is told %+v", st)
	}
	if code := e.seen("owner", `{"seen":[{"n":7,"turns":1}]}`); code != http.StatusNotFound {
		t.Errorf("an unknown session = %d", code)
	}
	if code, _, _ := e.call("owner", "GET", "/api/live/seen", ""); code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", code)
	}
	if code, _, _ := e.call("owner", "POST", "/api/live/seen", all, "Origin", "https://evil.example"); code != http.StatusForbidden {
		t.Errorf("cross-site = %d", code)
	}
	link, _, err := e.s.createGuestLink()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"api/live", "api/live/seen"} {
		if code, _, _ := e.call("guest", "POST", link+p, all); code < 400 {
			t.Errorf("a guest on %s = %d", p, code)
		}
	}
	if st := e.selfRow("owner"); st.Unread != endedFinished {
		t.Fatalf("a refused mark took: %+v", st)
	}
	// Marking takes no control: a second browser may, while the owner holds it.
	if code := e.seen("phone", all); code != http.StatusOK {
		t.Errorf("a second client = %d", code)
	}
	if h := e.s.controlView("owner").Holder; h == nil || h.Client != "owner" {
		t.Errorf("holder = %+v", h)
	}
}

// A child counts its own turns; the front hears of them and keeps what was
// seen, also when the page of the child is ahead of the list.
func TestUnreadOfALiveChild(t *testing.T) {
	r := newLiveRig(t)
	path := r.start(`{"action":"start"}`)
	if code, out, _ := r.do("POST", path+"api/prompt", `{"text":"write it"}`, nil); code != 200 {
		t.Fatalf("prompt = %d %s", code, out)
	}
	r.waitState(1, liveNeeds)
	var state struct{ Permission struct{ ID string } }
	_, out, _ := r.do("GET", path+"api/state", "", nil)
	if err := json.Unmarshal([]byte(out), &state); err != nil || state.Permission.ID == "" {
		t.Fatalf("no pending permission in %s", out)
	}
	r.do("POST", path+"api/permission", `{"decision":"allow","id":"`+state.Permission.ID+`"}`, nil)
	// The child has ended its turn, and the front has not asked since.
	waitFor(t, func() bool {
		_, out, _ := r.do("GET", path+"api/state", "", nil)
		var got struct{ Status statusPayload }
		return json.Unmarshal([]byte(out), &got) == nil && got.Status.Turns == 1
	})
	if code, out, _ := r.do("POST", "/api/live/seen", `{"seen":[{"n":1,"turns":1}]}`, nil); code != 200 {
		t.Fatalf("seen = %d %s", code, out)
	}
	if st := r.waitState(1, liveIdle); st.Unread != "" || st.Turns != 1 {
		t.Errorf("the child once seen = %+v", st)
	}
	r.s.live.mu.Lock()
	r.s.live.children[1].seen = 0
	r.s.live.mu.Unlock()
	if st := r.waitState(1, liveIdle); st.Unread != endedFinished {
		t.Errorf("the child unseen = %+v", st)
	}
	if code, _, _ := r.do("POST", "/s/1/api/live/seen", `{"seen":[]}`, nil); code != http.StatusNotFound {
		t.Errorf("a child's own mark route = %d", code)
	}
	if code, _, _ := r.do("POST", "/api/live/seen", `{"seen":[]}`, map[string]string{}); code != http.StatusUnauthorized {
		t.Errorf("no token = %d", code)
	}
}
