package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

func wire(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A side conversation sends the parent's prefix byte for byte, leaves the
// parent's history and next request as if it never happened, refuses to
// change anything, and is paid for by the session.
func TestSideConversationSharesThePrefixAndLeavesNoTrace(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		text("main answer"),
		toolCall("s1", "write_file", `{"path":"x.txt","content":"x"}`),
		toolCall("s2", "todo", `{"todos":[{"content":"c","status":"pending"}]}`),
		toolCall("s3", "read_file", `{"path":"a.txt"}`),
		text("side one"),
		text("side two"),
		text("next main answer"),
	}}
	a, root := newAgent(t, f, nil)
	a.AutoApprove = true
	a.Tools.Add(&TodoTool{Parent: a})
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Log = sess
	ctx := context.Background()
	quiet := func(Event) {}
	if err := a.Run(ctx, "main question", quiet); err != nil {
		t.Fatal(err)
	}
	main := f.requests[0]
	before := wire(t, a.Messages)
	spent := a.UsageSnapshot().InputTokens
	events := len(sess.Events())

	side, err := a.OpenSide()
	if err != nil {
		t.Fatal(err)
	}
	var refused []string
	seeRefusals := func(e Event) {
		if e.Kind == EvToolResult && e.IsError {
			refused = append(refused, e.Call.Name+": "+e.Output)
		}
	}
	for _, q := range []string{"side question", "and another"} {
		if err := side.Ask(ctx, []llm.Block{{Type: llm.BlockText, Text: q}}, seeRefusals); err != nil {
			t.Fatal(err)
		}
	}
	if got := side.LastAnswer(); got != "side two" {
		t.Errorf("last answer = %q", got)
	}
	// The write and the to-do list were refused; the read ran.
	if len(refused) != 2 || !strings.HasPrefix(refused[0], "write_file: ") || !strings.HasPrefix(refused[1], "todo: ") {
		t.Errorf("refused = %q", refused)
	}
	if _, err := os.Stat(filepath.Join(root, "x.txt")); err == nil {
		t.Error("a side conversation wrote a file")
	}
	for i, req := range f.requests[1:6] {
		if req.System != main.System {
			t.Fatalf("request %d: system prompt differs", i)
		}
		if wire(t, req.Tools) != wire(t, main.Tools) {
			t.Fatalf("request %d: tools differ", i)
		}
		if n := len(main.Messages); wire(t, req.Messages[:n]) != wire(t, main.Messages) {
			t.Fatalf("request %d: the history is not a prefix", i)
		}
	}
	// Each side request appends to the one before it.
	for i := 2; i < 6; i++ {
		prev := f.requests[i-1].Messages
		if wire(t, f.requests[i].Messages[:len(prev)]) != wire(t, prev) {
			t.Fatalf("side request %d rewrote what the one before sent", i)
		}
	}
	if got := wire(t, a.Messages); got != before {
		t.Errorf("the main history changed:\n%s\n%s", before, got)
	}
	if got := a.UsageSnapshot().InputTokens - spent; got != 5 {
		t.Errorf("the session counted %d input tokens of the side's 5", got)
	}
	for _, e := range sess.Events()[events:] {
		if e.Type != session.TypeUsage {
			t.Errorf("the side conversation logged a %s event", e.Type)
		}
	}
	if err := a.Run(ctx, "next main question", quiet); err != nil {
		t.Fatal(err)
	}
	next := f.requests[6].Messages
	want := append(copyMessages(main.Messages), llm.TextMessage(llm.RoleAssistant, "main answer"), llm.TextMessage(llm.RoleUser, "next main question"))
	if wire(t, next) != wire(t, want) {
		t.Errorf("the next main request carries the side conversation:\n%s", wire(t, next))
	}
}

// Keeping brings the last answer, and only it, into the next main turn.
func TestSideKeepAddsOnlyTheAnswer(t *testing.T) {
	f := &fake{responses: []*llm.Response{text("main answer"), text("first"), text("kept"), text("ok")}}
	a, _ := newAgent(t, f, nil)
	ctx := context.Background()
	quiet := func(Event) {}
	if err := a.Run(ctx, "q", quiet); err != nil {
		t.Fatal(err)
	}
	side, err := a.OpenSide()
	if err != nil {
		t.Fatal(err)
	}
	if got := side.LastAnswer(); got != "" {
		t.Errorf("before any side turn the last answer is %q", got)
	}
	for _, q := range []string{"one", "two"} {
		if err := side.Ask(ctx, []llm.Block{{Type: llm.BlockText, Text: q}}, quiet); err != nil {
			t.Fatal(err)
		}
	}
	side.Keep(side.KeepNote(side.LastAnswer()))
	if err := a.Run(ctx, "go on", quiet); err != nil {
		t.Fatal(err)
	}
	got := wire(t, f.requests[3].Messages)
	if !strings.Contains(got, "kept") || strings.Contains(got, "first") || strings.Contains(got, `"one"`) {
		t.Errorf("next main request: %s", got)
	}
}

// The tools that keep state without changing a file are refused too.
func TestSideRefusesStatefulTools(t *testing.T) {
	a := &Agent{Provider: &fake{}, Model: "m"}
	a.Tools = tool.NewRegistry(tool.ReadFile{}, tool.WriteFile{}, &TodoTool{Parent: a}, &Task{Parent: a})
	side, err := a.OpenSide()
	if err != nil {
		t.Fatal(err)
	}
	if got := side.kid.agent.Tools.Names(); len(got) != 1 || got[0] != "read_file" {
		t.Errorf("runnable in a side conversation: %v", got)
	}
	// Providers may key the prompt cache on the session.
	if got, want := side.kid.agent.sessionID(), a.sessionID(); got != want {
		t.Errorf("session id %q, want the parent's %q", got, want)
	}
}
