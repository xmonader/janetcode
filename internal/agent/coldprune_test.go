package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// bigHistory is n reads of different files, each result about size bytes,
// after a first read that a later identical one supersedes.
func bigHistory(n, size int) []llm.Message {
	msgs := []llm.Message{llm.TextMessage(llm.RoleUser, "start")}
	read := func(id, path, body string) {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "read_file", Input: json.RawMessage(fmt.Sprintf(`{"path":%q}`, path))}}},
			llm.ToolResultMessage(llm.ToolResult(id, body, false)))
	}
	read("first", "f0.txt", "STALE "+strings.Repeat("old words ", size/10))
	for i := range n {
		read(fmt.Sprintf("r%d", i), fmt.Sprintf("f%d.txt", i), fmt.Sprintf("ORIGINAL-%d ", i)+strings.Repeat("some words ", size/11))
	}
	return append(msgs, llm.TextMessage(llm.RoleAssistant, "done"))
}

func coldAgent(t *testing.T, f *fake, history []llm.Message, idle time.Duration) (*Agent, *session.Session) {
	t.Helper()
	a, root := newAgent(t, f, nil)
	sess, err := session.New(t.TempDir(), root, "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Log = sess
	a.Archive = NewArchive(t.TempDir())
	a.ColdPrune = true
	for _, m := range history {
		a.appendMessage(m)
		typ := session.TypeUserMessage
		if m.Role == llm.RoleAssistant {
			typ = session.TypeAssistant
		}
		m := m
		a.logEvent(session.Event{Type: typ, Surface: true, Message: &m})
	}
	a.clock.used = time.Now().Add(-idle)
	return a, sess
}

func results(msgs []llm.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				sb.WriteString(b.Text + "\n")
			}
		}
	}
	return sb.String()
}

func TestColdPruneTrimsAfterExpiry(t *testing.T) {
	f := &fake{responses: []*llm.Response{text("ok")}}
	a, sess := coldAgent(t, f, bigHistory(12, 12_000), 2*time.Hour)
	before := len(results(a.Messages))
	evs, emit := collect()
	if err := a.Run(context.Background(), "go on", emit); err != nil {
		t.Fatal(err)
	}
	sent := results(f.requests[0].Messages)
	if len(sent) >= before*3/4 {
		t.Fatalf("sent %d bytes of results, was %d", len(sent), before)
	}
	said := false
	for _, e := range *evs {
		said = said || e.Kind == EvNotice && strings.Contains(e.Text, "trimmed old tool results")
	}
	if !said {
		t.Fatal("no notice")
	}
	// The originals of a trimmed and of a superseded result are readable.
	for _, want := range []string{"ORIGINAL-1 ", "STALE "} {
		found := false
		for i := 1; i < 40 && !found; i++ {
			out, err := (&ExpandOutput{Archive: a.Archive}).Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"id":"ctx-%d","offset":1,"limit":1}`, i)))
			found = err == nil && strings.Contains(out, want)
		}
		if !found {
			t.Fatalf("original %q not in the archive", want)
		}
	}
	if !strings.Contains(sent, "the original is saved as ctx-") {
		t.Fatal("a superseded result does not name its archive id")
	}
	// The log holds what the model was shown.
	rebuilt := session.FoldSurface(sess.Events())
	if results(rebuilt) != results(a.Messages) {
		t.Fatal("the log does not fold to the pruned history")
	}
}

func TestColdPruneHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		history []llm.Message
		idle    time.Duration
		off     bool
	}{
		"cache still warm":   {bigHistory(12, 12_000), time.Minute, false},
		"switched off":       {bigHistory(12, 12_000), 2 * time.Hour, true},
		"too little to gain": {bigHistory(7, 6_000), 2 * time.Hour, false},
	} {
		f := &fake{responses: []*llm.Response{text("ok")}}
		a, _ := coldAgent(t, f, tc.history, tc.idle)
		a.ColdPrune = !tc.off
		want := results(a.Messages)
		if err := a.Run(context.Background(), "go on", nil); err != nil {
			t.Fatal(err)
		}
		if results(f.requests[0].Messages) != want {
			t.Errorf("%s: results were rewritten", name)
		}
	}
}
