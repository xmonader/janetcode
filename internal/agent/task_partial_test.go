package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// childScript answers a subagent's model calls from a function of the call
// number and the request, so a test can make the Nth call stall, fail or
// reach for another tool.
type childScript struct {
	mu    sync.Mutex
	n     int
	reply func(ctx context.Context, n int, req llm.Request) (*llm.Response, error)
}

func (c *childScript) Name() string { return "fake" }
func (c *childScript) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	c.mu.Lock()
	c.n++
	n := c.n
	c.mu.Unlock()
	return c.reply(ctx, n, req)
}

func (c *childScript) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// isClosingAsk reports whether req is the harness's closing call for a
// stopped subagent.
func isClosingAsk(req llm.Request) bool {
	last := req.Messages[len(req.Messages)-1]
	return last.Role == llm.RoleUser && strings.Contains(last.Text(), "You have reached your limit")
}

// readWithNote is a reply that says something and then reads path.
func readWithNote(id, note, path string) *llm.Response {
	r := toolCall(id, "read_file", `{"path":"`+path+`"}`)
	r.Message.Blocks = append([]llm.Block{{Type: llm.BlockText, Text: note}}, r.Message.Blocks...)
	return r
}

func textReply(s string) *llm.Response {
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, s), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 1, OutputTokens: 1}}
}

// runChild runs one read-only subagent under prov and returns the task
// tool's result.
func runChild(t *testing.T, prov llm.Provider, task *Task) (string, error) {
	t.Helper()
	root := t.TempDir()
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	parent := &Agent{Provider: prov, Model: "m", System: "sys", AutoApprove: true}
	task.Parent = parent
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, task)
	return task.Run(context.Background(), json.RawMessage(`{"description":"look","prompt":"explore it"}`))
}

func TestSubagentIterationLimitReturnsPartialSummary(t *testing.T) {
	paths := []string{"a.txt", "b.txt", "c.txt"}
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if isClosingAsk(req) {
			return textReply("FOUND: the answer is in a.txt"), nil
		}
		return toolCall("c"+string(rune('0'+n)), "read_file", `{"path":"`+paths[(n-1)%3]+`"}`), nil
	}}
	out, err := runChild(t, prov, &Task{MaxIterations: 2})
	if err != nil {
		t.Fatalf("a subagent at its iteration limit must hand back findings, got error: %v", err)
	}
	for _, want := range []string{"stopped at the iteration limit; partial findings:", "FOUND: the answer is in a.txt", "continue with task continue="} {
		if !strings.Contains(out, want) {
			t.Errorf("result lacks %q:\n%s", want, out)
		}
	}
}

func TestSubagentSummaryCallFailsFallsBackToNotesAndFiles(t *testing.T) {
	notes := map[int]string{1: "NOTE-ONE saw the loader", 2: "NOTE-TWO saw the cache"}
	paths := []string{"a.txt", "b.txt"}
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if isClosingAsk(req) {
			return nil, strErr("provider is down")
		}
		return readWithNote("c"+string(rune('0'+n)), notes[n], paths[n-1]), nil
	}}
	out, err := runChild(t, prov, &Task{MaxIterations: 2})
	if err != nil {
		t.Fatalf("fallback must not be an error: %v", err)
	}
	for _, want := range []string{"stopped at the iteration limit; partial findings:", "NOTE-ONE", "NOTE-TWO", "Files it read: a.txt, b.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("result lacks %q:\n%s", want, out)
		}
	}
}

func TestSubagentStallRetriesOnceAndSucceeds(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if n == 1 {
			return nil, &llm.StreamStalled{Limit: time.Second}
		}
		return textReply("REPORT after retry"), nil
	}}
	out, err := runChild(t, prov, &Task{})
	if err != nil {
		t.Fatalf("one stall must be retried, got: %v", err)
	}
	if !strings.HasPrefix(out, "REPORT after retry") || prov.calls() != 2 {
		t.Fatalf("calls=%d out=%q", prov.calls(), out)
	}
}

func TestSubagentSecondStallCarriesPartialFindings(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if n == 1 {
			return readWithNote("c1", "NOTE-ONE the entry point is main.go", "a.txt"), nil
		}
		return nil, &llm.StreamStalled{Limit: time.Second}
	}}
	out, err := runChild(t, prov, &Task{})
	if err != nil {
		t.Fatalf("a stalled subagent must hand back what it has, got error: %v", err)
	}
	for _, want := range []string{"model stream stalled", "partial findings:", "NOTE-ONE the entry point is main.go", "Files it read: a.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("result lacks %q:\n%s", want, out)
		}
	}
	// One good call, then the stalled call and its single retry; no
	// closing call is spent on a provider that has just gone silent.
	if prov.calls() != 3 {
		t.Fatalf("calls = %d, want 3", prov.calls())
	}
}

func TestSubagentOtherErrorsStillFail(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		return nil, strErr("401 bad key")
	}}
	if _, err := runChild(t, prov, &Task{}); err == nil || !strings.Contains(err.Error(), "subagent failed") {
		t.Fatalf("err = %v, want a plain failure", err)
	}
}

// A stream that goes silent after its first byte is cut at the read-only
// bound, not the provider's hour, and the retry then succeeds.
func TestReadOnlySubagentUsesShorterIdle(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if n > 1 {
			return textReply("REPORT"), nil
		}
		ctx, wd := llm.Watch(ctx, llm.StreamLimits{Idle: time.Hour, Max: -1})
		defer wd.Stop()
		wd.Tick() // the first byte arrived, then nothing more
		select {
		case <-ctx.Done():
			return nil, wd.Wrap(ctx.Err())
		case <-time.After(10 * time.Second):
			return textReply("never stalled"), nil
		}
	}}
	start := time.Now()
	out, err := runChild(t, prov, &Task{ReadOnlyStreamIdle: 50 * time.Millisecond})
	if err != nil || !strings.HasPrefix(out, "REPORT") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("stall took %s; the read-only idle cap did not apply", took)
	}
}
