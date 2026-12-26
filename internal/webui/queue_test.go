package webui

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func queueOf(texts ...string) []queuedItem {
	var out []queuedItem
	for i, t := range texts {
		out = append(out, queuedItem{n: i + 1, text: t})
	}
	return out
}

func (e *ctlEnv) queue() []queueView { return e.s.statusNow().Queue }

func (e *ctlEnv) queueDo(client, id, action string) (int, string) {
	e.t.Helper()
	b, _ := json.Marshal(map[string]string{"id": id, "action": action})
	code, out, _ := e.call(client, "POST", "/api/queue", string(b))
	return code, out
}

func queueTexts(q []queueView) []string {
	var out []string
	for _, v := range q {
		out = append(out, v.Text)
	}
	return out
}

func TestQueueListEditMoveDelete(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	for _, p := range []string{"first", "a", "b", "c", "/effort high"} {
		if code, out := e.prompt("owner", p); code != http.StatusOK {
			t.Fatal(code, out)
		}
	}
	q := e.queue()
	if got := queueTexts(q); !slices.Equal(got, []string{"a", "b", "c", "/effort high"}) {
		t.Fatalf("queue = %q", got)
	}
	if set := q[3]; !set.Setting || set.Editable || strings.Contains(set.Text, settingMark) {
		t.Fatalf("setting entry = %+v", set)
	}
	for _, c := range []struct{ id, action string }{{q[2].ID, "up"}, {q[0].ID, "down"}, {q[0].ID, "down"}} {
		if code, out := e.queueDo("owner", c.id, c.action); code != http.StatusOK {
			t.Fatal(code, out)
		}
	}
	if got := queueTexts(e.queue()); !slices.Equal(got, []string{"c", "b", "a", "/effort high"}) {
		t.Fatalf("after moves = %q", got)
	}
	code, out := e.queueDo("owner", q[1].ID, "edit")
	if code != http.StatusOK || !strings.Contains(out, `"text":"b"`) {
		t.Fatal(code, out)
	}
	// The id is gone with the entry: it must not reach a neighbour.
	for _, action := range []string{"delete", "edit", "up", "send"} {
		if code, _ := e.queueDo("owner", q[1].ID, action); code != http.StatusConflict {
			t.Fatalf("%s on a removed entry = %d", action, code)
		}
	}
	for _, action := range []string{"edit", "send"} {
		if code, _ := e.queueDo("owner", q[3].ID, action); code != http.StatusConflict {
			t.Fatalf("%s of a setting = %d", action, code)
		}
	}
	if code, out := e.queueDo("owner", q[0].ID, "delete"); code != http.StatusOK {
		t.Fatal(code, out)
	}
	if got := queueTexts(e.queue()); !slices.Equal(got, []string{"c", "/effort high"}) {
		t.Fatalf("queue = %q", got)
	}
}

func TestQueueStartedEntryConflicts(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	e.prompt("owner", "next")
	id := e.queue()[0].ID
	e.prov.open()
	waitFor(t, func() bool { running, n := e.s.busyQueued(); return !running && n == 0 })
	if code, out := e.queueDo("owner", id, "delete"); code != http.StatusConflict || !strings.Contains(out, "started") {
		t.Fatal(code, out)
	}
}

func TestQueueSendNowSteers(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	e.prompt("owner", "hurry")
	if code, out := e.queueDo("owner", e.queue()[0].ID, "send"); code != http.StatusOK {
		t.Fatal(code, out)
	}
	if n := len(e.queue()); n != 0 {
		t.Fatalf("%d still queued", n)
	}
	// The note reaches the conversation, at the latest with the next turn.
	e.prov.open()
	waitFor(t, func() bool { running, _ := e.s.busyQueued(); return !running })
	e.prompt("owner", "after")
	waitFor(t, func() bool {
		e.prov.mu.Lock()
		defer e.prov.mu.Unlock()
		return slices.ContainsFunc(e.prov.seen, func(s string) bool { return strings.Contains(s, "hurry") })
	})
}

// Only the controller changes the queue; a guest does not see it at all.
func TestQueueIsTheControllers(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	e.prompt("owner", "secret plan")
	id := e.queue()[0].ID
	if code, out := e.queueDo("someone-else", id, "delete"); code != http.StatusConflict || !strings.Contains(out, "conflict") {
		t.Fatal(code, out)
	}
	defer e.s.ctl.Watch("watcher")()
	if code, _ := e.queueDo("watcher", id, "delete"); code != http.StatusConflict {
		t.Fatal("an observer changed the queue")
	}
	if len(e.queue()) != 1 {
		t.Fatal("the queue changed")
	}
	st := e.s.statusNow()
	v, ok := guestView(envelope{Type: "status", Status: &st})
	if b, _ := json.Marshal(v); !ok || strings.Contains(string(b), "secret plan") {
		t.Fatalf("guest status = %s", b)
	}
}
