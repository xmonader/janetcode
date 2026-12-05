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
)

// resultOf is the text of the result answering call id in msgs.
func resultOf(msgs []llm.Message, id string) (string, bool) {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult && b.ToolUseID == id {
				return b.Text, true
			}
		}
	}
	return "", false
}

func inputOf(msgs []llm.Message, id string) json.RawMessage {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolUse && b.ID == id {
				return b.Input
			}
		}
	}
	return nil
}

func editAgent(t *testing.T, f *fake) (*Agent, *session.Memory) {
	a, root := newAgent(t, f, nil)
	os.WriteFile(filepath.Join(root, "big.txt"), []byte(strings.Repeat("filler line\n", 200)), 0o644)
	mem := &session.Memory{}
	a.Log = mem
	a.Tools.Add(&ContextEdit{Parent: a})
	return a, mem
}

// The edit reaches the next request, the call stays paired with its
// result, and a resumed session folds to the edited history.
func TestContextEditShortensAnEarlierResult(t *testing.T) {
	long := strings.Repeat("x", 400)
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "read_file", `{"path":"big.txt"}`),
		toolCall("t2", "write_file", `{"path":"out.txt","content":"`+long+`"}`),
		toolCall("t3", "context_edit", `{"edits":[{"id":"t1","keep":"big.txt is filler"},{"id":"t2","keep":""}]}`),
		text("done"),
	}}
	a, mem := editAgent(t, f)
	if err := a.Run(context.Background(), "go", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	msgs := f.requests[3].Messages
	got, _ := resultOf(msgs, "t1")
	if got != "[result shortened by context_edit] big.txt is filler" {
		t.Fatalf("t1 result = %q", got)
	}
	got, _ = resultOf(msgs, "t2")
	if got != "[result removed by context_edit]" {
		t.Fatalf("t2 result = %q", got)
	}
	if in := string(inputOf(msgs, "t2")); strings.Contains(in, long) || !strings.Contains(in, `"path":"out.txt"`) {
		t.Fatalf("t2 input not elided, or its short arguments lost: %s", in)
	}
	if ack, _ := resultOf(msgs, "t3"); !strings.Contains(ack, "2 result(s) will be replaced") {
		t.Fatalf("ack = %q", ack)
	}
	folded := session.FoldSurface(mem.Events())
	if got, _ := resultOf(folded, "t1"); got != "[result shortened by context_edit] big.txt is filler" {
		t.Fatalf("resumed history has t1 = %q", got)
	}
}

// A batch with one bad edit changes nothing, and says why.
func TestContextEditRefusesABadBatchWhole(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "read_file", `{"path":"big.txt"}`),
		toolCall("t2", "context_edit", `{"edits":[{"id":"t1","keep":"ok"},{"id":"nope","keep":""}]}`),
		toolCall("t3", "context_edit", `{"edits":[{"id":"t1","keep":"`+strings.Repeat("y", 5000)+`"}]}`),
		text("done"),
	}}
	a, _ := editAgent(t, f)
	if err := a.Run(context.Background(), "go", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	msgs := f.requests[3].Messages
	if got, _ := resultOf(msgs, "t1"); !strings.Contains(got, "filler line") {
		t.Fatalf("t1 was edited by a refused batch: %q", got)
	}
	if got, _ := resultOf(msgs, "t2"); !strings.Contains(got, `"nope": no earlier tool call`) {
		t.Fatalf("unknown id not reported: %q", got)
	}
	if got, _ := resultOf(msgs, "t3"); !strings.Contains(got, "not shorter than the result") {
		t.Fatalf("longer keep not refused: %q", got)
	}
}

func TestElideInputKeepsShortArgumentsAndNonObjects(t *testing.T) {
	in := json.RawMessage(`{"path":"a.go","content":"` + strings.Repeat("z", elideAt+1) + `","n":3}`)
	var got map[string]any
	if err := json.Unmarshal(elideInput(in), &got); err != nil {
		t.Fatal(err)
	}
	if got["path"] != "a.go" || got["content"] != elided || got["n"] != float64(3) {
		t.Fatalf("got %v", got)
	}
	short := json.RawMessage(`{"path":"a.go"}`)
	if string(elideInput(short)) != string(short) {
		t.Fatal("an input with nothing to elide was rewritten")
	}
	if string(elideInput(json.RawMessage(`[1]`))) != `[1]` {
		t.Fatal("a non-object input was rewritten")
	}
}

// A server that numbers calls per reply repeats ids. An edit naming a
// repeated id is refused rather than applied to every call that has it.
func TestContextEditRefusesARepeatedID(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("call_0", "read_file", `{"path":"big.txt"}`),
		toolCall("call_0", "read_file", `{"path":"a.txt"}`),
		toolCall("call_9", "context_edit", `{"edits":[{"id":"call_0","keep":""}]}`),
		text("done"),
	}}
	a, _ := editAgent(t, f)
	if err := a.Run(context.Background(), "go", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	var edited, refused bool
	for _, m := range f.requests[3].Messages {
		for _, b := range m.Blocks {
			if b.Type != llm.BlockToolResult {
				continue
			}
			edited = edited || strings.Contains(b.Text, "removed by context_edit")
			refused = refused || strings.Contains(b.Text, "2 earlier calls share this id")
		}
	}
	if edited || !refused {
		t.Fatalf("edited=%v refused=%v", edited, refused)
	}
}

func TestContextEditStaysWithTheParent(t *testing.T) {
	if !parentOnlyTool(&ContextEdit{}) {
		t.Fatal("a subagent would be handed context_edit bound to its parent's history")
	}
}
