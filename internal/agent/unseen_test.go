package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// unseenHistory is a history whose newest message is a batch of parallel
// results, far over tailTokens, that no request has carried yet. An older
// result, which the model has been sent, comes before it.
func unseenHistory(n, size int) []llm.Message {
	read := func(id, path string) llm.Block {
		return llm.Block{Type: llm.BlockToolUse, ID: id, Name: "read_file", Input: json.RawMessage(`{"path":"` + path + `"}`)}
	}
	var uses, results []llm.Block
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("new%d", i)
		uses = append(uses, read(id, fmt.Sprintf("f%d.c", i)))
		results = append(results, llm.ToolResult(id, strings.Repeat("x", size), false))
	}
	// A long argument in the same reply stays whole too.
	uses = append(uses, llm.Block{Type: llm.BlockToolUse, ID: "w", Name: "write_file", Input: json.RawMessage(`{"path":"o.c","content":"` + strings.Repeat("c", 5000) + `"}`)})
	results = append(results, llm.ToolResult("w", "wrote o.c", false))
	return []llm.Message{
		llm.TextMessage(llm.RoleUser, "go"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{read("old", "old.c")}},
		llm.ToolResultMessage(llm.ToolResult("old", strings.Repeat("o", 9000), false)),
		{Role: llm.RoleAssistant, Blocks: uses},
		{Role: llm.RoleUser, Blocks: results},
	}
}

func unseenAgent(t *testing.T, f *fake, msgs []llm.Message) *Agent {
	reg := tool.NewRegistry(tool.ReadFile{Root: t.TempDir()}, tool.WriteFile{Root: t.TempDir()})
	return &Agent{Provider: f, Tools: reg, Model: "m", Archive: NewArchive(t.TempDir()), Messages: msgs}
}

// wholeBatch fails unless the newest n results and the call that asked
// for them are as they were.
func wholeBatch(t *testing.T, msgs []llm.Message, n, size int) {
	t.Helper()
	calls, results := msgs[len(msgs)-2], msgs[len(msgs)-1]
	for i := 0; i < n; i++ {
		if got := len(results.Blocks[i].Text); got != size {
			t.Fatalf("unseen result %d was cut from %d to %d bytes", i, size, got)
		}
	}
	if got := len(calls.Blocks[n].Input); got < 5000 {
		t.Fatalf("the last reply's call arguments were cut to %d bytes", got)
	}
}

func TestPruningLeavesUnseenResultsWhole(t *testing.T) {
	for name, prune := range map[string]func(a *Agent){
		"Prune":   func(a *Agent) { a.Prune() },
		"archive": func(a *Agent) { a.prune(true) },
		"pruneTo": func(a *Agent) { a.pruneTo(1) },
		"fast": func(a *Agent) {
			a.CompactAt = 1_000
			if err := a.CompactFast(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := unseenAgent(t, &fake{}, unseenHistory(7, 9000))
			prune(a)
			wholeBatch(t, a.Messages, 7, 9000)
			if got := len(a.Messages[2].Blocks[0].Text); got >= 9000 {
				t.Fatalf("the result already sent was not pruned: %d bytes", got)
			}
		})
	}
}

func TestMaybeCompactLeavesUnseenResultsWhole(t *testing.T) {
	a := unseenAgent(t, &fake{responses: []*llm.Response{text("SUMMARY")}}, unseenHistory(7, 9000))
	a.CompactAt = 4_000
	if err := a.maybeCompact(context.Background(), a.CompactAt, nil); err != nil {
		t.Fatal(err)
	}
	wholeBatch(t, a.Messages, 7, 9000)
}

// Once a reply follows them the results have been sent and are pruned as
// any other old result.
func TestPruneTrimsResultsOnceSent(t *testing.T) {
	msgs := append(unseenHistory(7, 9000), llm.TextMessage(llm.RoleAssistant, "read them"))
	a := unseenAgent(t, &fake{}, msgs)
	a.pruneTo(1)
	if got := a.Messages[4].Blocks[0].Text; !strings.HasPrefix(got, prunedPrefix) {
		t.Fatalf("a result the model has seen stayed: %d bytes", len(got))
	}
}

// A batch the window cannot hold is still shrunk once the provider has
// refused it, or the session could never send another request.
func TestOverflowShrinksAnUnseenBatchThatCannotFit(t *testing.T) {
	refused := errors.New("400: prompt is too long: 30000 tokens > 8000 maximum")
	f := &fake{errs: []error{refused, nil, refused},
		responses: []*llm.Response{nil, text("note"), nil, text("ok")}}
	a := unseenAgent(t, f, unseenHistory(7, 9000))
	a.CompactAt = 100_000
	var notices []string
	compactAt := a.CompactAt
	resp, err := a.callStep(context.Background(), &compactAt, func(e Event) {
		if e.Kind == EvNotice {
			notices = append(notices, e.Text)
		}
	})
	if err != nil {
		t.Fatalf("the step stayed over the window: %v (requests %d, notices %q)", err, len(f.requests), notices)
	}
	if resp.Message.Text() != "ok" {
		t.Fatalf("reply %q", resp.Message.Text())
	}
	last := f.requests[len(f.requests)-1].Messages
	got := last[len(last)-1].Blocks[0].Text
	if len(got) > pruneKeep+400 {
		t.Fatalf("the accepted request still carried %d bytes of one result", len(got))
	}
	// Trimmed or replaced by a placeholder, the text names the entry.
	id := regexp.MustCompile(`ctx-\d+`).FindString(got)
	if _, body, err := a.Archive.Get(id); err != nil || len(body) != 9000 {
		t.Fatalf("the cut result is not archived whole under %q: %d bytes, %v", id, len(body), err)
	}
}

// Nothing left to shrink: the provider's refusal is returned, without
// asking again for ever.
func TestOverflowWithNothingToShrinkReturnsTheError(t *testing.T) {
	refused := errors.New("400: prompt is too long: 30000 tokens > 8000 maximum")
	f := &fake{errs: []error{refused, refused, refused, refused}}
	a := unseenAgent(t, f, []llm.Message{llm.TextMessage(llm.RoleUser, "go")})
	compactAt := 100_000
	_, err := a.callStep(context.Background(), &compactAt, func(Event) {})
	if err == nil || len(f.requests) > 3 {
		t.Fatalf("err %v after %d requests", err, len(f.requests))
	}
}

// A session resumed cold with results at its end: they never reached the
// model, so the trim before the turn leaves them and takes the older ones.
func TestColdPruneOnResumeLeavesUnseenResultsWhole(t *testing.T) {
	history := bigHistory(12, 12_000)
	history = append(history[:len(history)-1], unseenHistory(7, 9000)[3:]...)
	f := &fake{responses: []*llm.Response{text("ok")}}
	a, _ := coldAgent(t, f, history, 2*time.Hour)
	if err := a.Run(context.Background(), "go on", nil); err != nil {
		t.Fatal(err)
	}
	sent := results(f.requests[0].Messages)
	if strings.Count(sent, strings.Repeat("x", 9000)) != 7 {
		t.Fatal("the unsent results were cut before the request that first carried them")
	}
	if strings.Contains(sent, "STALE old words old words") {
		t.Fatal("the older results were not trimmed")
	}
}
