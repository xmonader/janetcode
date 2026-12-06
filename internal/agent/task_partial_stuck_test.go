package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// A subagent the loop detector stops has paid for its whole run; the
// parent gets the transcript fallback, not a bare error, and no closing
// call is spent on a model that was going in circles.
func TestSubagentStuckReturnsPartialFindings(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if isClosingAsk(req) {
			t.Error("a closing call was made for a stuck subagent")
		}
		return readWithNote("c"+string(rune('a'+n)), "NOTE-LOOP still looking at a.txt", "a.txt"), nil
	}}
	out, err := runChild(t, prov, &Task{})
	if err != nil {
		t.Fatalf("a stuck subagent must hand back findings, got error: %v", err)
	}
	for _, want := range []string{"partial findings:", "going in circles", "NOTE-LOOP", "Files it read: a.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("result lacks %q:\n%s", want, out)
		}
	}
}

// A provider error after the child did real work still hands the parent
// what it found; one before any work stays an error.
func TestSubagentProviderErrorKeepsWork(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		if n == 1 {
			return readWithNote("c1", "NOTE-FOUND the bug is in a.txt", "a.txt"), nil
		}
		return nil, errors.New("401 bad key")
	}}
	out, err := runChild(t, prov, &Task{})
	if err != nil {
		t.Fatalf("a failed subagent that did work must hand back findings, got: %v", err)
	}
	for _, want := range []string{"NOTE-FOUND", "401 bad key", "task continue="} {
		if !strings.Contains(out, want) {
			t.Errorf("result lacks %q:\n%s", want, out)
		}
	}
}

func TestSubagentProviderErrorBeforeWorkIsError(t *testing.T) {
	prov := &childScript{reply: func(ctx context.Context, n int, req llm.Request) (*llm.Response, error) {
		return nil, errors.New("401 bad key")
	}}
	if _, err := runChild(t, prov, &Task{}); err == nil || !strings.Contains(err.Error(), "subagent failed") {
		t.Fatalf("want the error as before, got %v", err)
	}
}

func TestPartialLabelCoversReasoningLoop(t *testing.T) {
	if _, ok := partialLabel(ErrReasoningLoop); !ok {
		t.Fatal("ErrReasoningLoop gets no partial findings")
	}
	if _, ok := partialLabel(errors.New("401 bad key")); ok {
		t.Fatal("a plain failure must stay a failure")
	}
}

// Text a history merely ends on is not a summary: when the closing call
// failed, the fallback must say so instead of presenting a stray message.
func TestPartialFindingsOnlyCallsClosingTextASummary(t *testing.T) {
	child := &Agent{}
	child.Messages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "go"),
		llm.TextMessage(llm.RoleAssistant, "STRAY note, not a summary"),
	}
	out := partialFindings(child, "stopped", ErrStuck)
	if !strings.Contains(out, "no summary could be written") || !strings.Contains(out, "STRAY note") {
		t.Fatalf("stray text presented as a summary:\n%s", out)
	}
	child.Messages = child.Messages[:1]
	child.appendClosing("REAL summary", func(Event) {})
	out = partialFindings(child, "stopped", ErrMaxIterations)
	if strings.Contains(out, "no summary could be written") || !strings.Contains(out, "REAL summary") {
		t.Fatalf("closing text not returned as the summary:\n%s", out)
	}
}
