package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
)

// readReplay opens /events, with lastID as a reconnecting EventSource
// sends it, and reads up to the first live status: the whole replay. It
// returns the bytes read, the entries' states in the order they came and
// the last id.
func readReplay(t *testing.T, url, lastID string) (size int, entries []entry, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/events", nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		size += len(sc.Bytes())
		if v, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			id = v
			continue
		}
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e envelope
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == "status" && e.Seq == 0 {
			return size, entries, id
		}
		if e.Entry != nil {
			entries = append(entries, *e.Entry)
		}
	}
	t.Fatalf("the stream ended in its replay after %d bytes: %v", size, sc.Err())
	return
}

// Every streamed delta logs the whole answer so far, and a page that
// connected got them all: over 100 MB for a 70 KB answer. It was dropped
// for falling behind before it had read them, and started again.
func TestReplayOfALongAnswerSendsItOnce(t *testing.T) {
	s := newServer(context.Background(), Options{})
	const delta = "lorem ipsum dolor "
	s.apply(agent.Event{Kind: agent.EvThinking, Text: "let me see"})
	for range 1000 {
		s.apply(agent.Event{Kind: agent.EvText, Text: delta})
	}
	s.apply(agent.Event{Kind: agent.EvVerdict, Text: "tests pass"})
	// Stamps the answer, which by now has the verdict after it.
	s.apply(agent.Event{Kind: agent.EvTurnDone})
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	size, entries, _ := readReplay(t, ts.URL, "")
	if whole := len(delta) * 1000; size > 2*whole {
		t.Fatalf("the replay of a %d byte answer is %d bytes", whole, size)
	}
	var kinds []string
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, " "); got != "thinking assistant verdict" {
		t.Fatalf("replayed %s; want each entry once, in the order of the thread", got)
	}
	if a := entries[1]; a.Text != strings.Repeat(delta, 1000) || !a.Done {
		t.Fatalf("the answer came back as %d bytes, done %v", len(a.Text), a.Done)
	}
}

// A page that reconnects says which event it got last. The header was
// ignored, so it was sent everything again.
func TestReconnectResumesAfterTheLastEvent(t *testing.T) {
	s := newServer(context.Background(), Options{})
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	s.notice("one")
	s.notice("two")
	_, entries, id := readReplay(t, ts.URL, "")
	if len(entries) != 2 || id == "" {
		t.Fatalf("first connection: %d entries, last id %q", len(entries), id)
	}
	s.notice("three")
	if _, entries, _ := readReplay(t, ts.URL, id); len(entries) != 1 || entries[0].Text != "three" {
		t.Fatalf("after a reconnect: %+v, want only what it missed", entries)
	}
	// An id from before a restart counts events this server never had.
	_, seq, _ := strings.Cut(id, ".")
	for _, foreign := range []string{"EARLIERRUN." + seq, seq, "nonsense"} {
		if _, entries, _ := readReplay(t, ts.URL, foreign); len(entries) != 3 {
			t.Fatalf("Last-Event-ID %q: %d entries, want all 3", foreign, len(entries))
		}
	}
}

// Wherever a client's connection is cut, resuming from the last seq it saw
// leaves it with every entry as it stands.
func TestReplayResumedAnywhereMissesNothing(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	s := newServer(context.Background(), Options{})
	now := map[string]string{} // every entry as it stands
	change := func(n int) {
		for range n {
			id := fmt.Sprintf("e%d", rng.Intn(12))
			now[id] = fmt.Sprint(rng.Int())
			s.emitEntry(entry{ID: id, Text: now[id]})
		}
	}
	replay := func(since int) []envelope {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.replayLocked(since)
	}
	for range 200 {
		page, last := map[string]string{}, 0
		for range 4 {
			change(rng.Intn(10))
			got := replay(last)
			for _, e := range got[:rng.Intn(len(got)+1)] {
				if e.Seq <= last {
					t.Fatalf("seq %d after %d", e.Seq, last)
				}
				page[e.Entry.ID], last = e.Entry.Text, e.Seq
			}
		}
		for _, e := range replay(last) {
			page[e.Entry.ID] = e.Entry.Text
		}
		if !maps.Equal(page, now) {
			t.Fatalf("the page has %v, the thread is %v", page, now)
		}
	}
}

// A card keeps its place in the log for as long as it changes, so trimming
// goes by when an event happened: a tool that ran long and finished while
// the page was away is still news to it.
func TestTrimmingTheLogKeepsWhatHappenedLast(t *testing.T) {
	s := newServer(context.Background(), Options{})
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	s.emitEntry(entry{ID: "e1", Kind: "tool", Text: "running"})
	for range maxLog - 10 {
		s.emit(envelope{Type: "status"})
	}
	last := fmt.Sprintf("%s.%d", s.run, s.seq)
	s.emitEntry(entry{ID: "e1", Kind: "tool", Text: "finished"})
	for range 20 {
		s.emit(envelope{Type: "status"})
	}
	if n := len(s.log); n > maxLog || n < keptLog {
		t.Fatalf("%d events kept", n)
	}
	if _, got, _ := readReplay(t, ts.URL, last); len(got) != 1 || got[0].Text != "finished" {
		t.Errorf("the page resumed with %+v, want the finished card", got)
	}
}

// An entry added between the thread being cleared and the event that says
// so is part of the new thread once it changes again.
func TestReplayPutsNoEntryBeforeAReset(t *testing.T) {
	s := newServer(context.Background(), Options{})
	id := s.add(entry{Kind: "tool", Text: "a"})
	s.emit(envelope{Type: "reset"})
	s.update(id, func(e *entry) { e.Text = "b" })
	var order []string
	for _, e := range s.replayLocked(0) {
		order = append(order, e.Type)
	}
	if got := strings.Join(order, " "); got != "reset entry" {
		t.Errorf("replay = %q, want the reset first", got)
	}
}
