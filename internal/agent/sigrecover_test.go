package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

type sigStatusErr struct {
	status int
	msg    string
}

func (e sigStatusErr) Error() string            { return fmt.Sprintf("%s (HTTP %d)", e.msg, e.status) }
func (e sigStatusErr) HTTPStatus() int          { return e.status }
func (e sigStatusErr) RetryHint() time.Duration { return 0 }

func thinkingHistory() []llm.Message {
	return []llm.Message{
		llm.TextMessage(llm.RoleUser, "first"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{
			{Type: llm.BlockThinking, Text: "plan", Signature: "sig-1"},
			{Type: llm.BlockText, Text: "answer one"},
		}},
	}
}

func countThinking(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockThinking {
				n++
			}
		}
	}
	return n
}

func TestIsThinkingSignatureError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{sigStatusErr{400, "messages.1.content.0: Invalid `signature` in `thinking` block"}, true},
		{sigStatusErr{400, "thinking.signature: Field required"}, true},
		{sigStatusErr{400, "`thinking` blocks in the latest assistant message cannot be modified"}, true},
		{sigStatusErr{500, "Invalid `signature` in `thinking` block"}, false},
		{sigStatusErr{400, "prompt is too long"}, false},
		{sigStatusErr{400, "invalid signature on the webhook"}, false},
		{fmt.Errorf("signature thinking"), false},
		{nil, false},
	} {
		if got := isThinkingSignatureError(tc.err); got != tc.want {
			t.Errorf("%v: got %v want %v", tc.err, got, tc.want)
		}
	}
}

// A signature refusal drops the stored thinking and retries once; the
// retried request has none, and so do the later ones of the session.
func TestSignatureRefusalDropsThinkingAndRetriesOnce(t *testing.T) {
	f := &fake{
		errs:      []error{sigStatusErr{400, "messages.1.content.0: Invalid `signature` in `thinking` block"}},
		responses: []*llm.Response{nil, text("recovered"), text("again")},
	}
	a := &Agent{Provider: f, Model: "m", Messages: thinkingHistory()}
	evs, emit := collect()
	if err := a.Run(context.Background(), "next", emit); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("requests = %d, want the failed one and one retry", len(f.requests))
	}
	if countThinking(f.requests[0].Messages) != 1 || countThinking(f.requests[1].Messages) != 0 {
		t.Fatalf("thinking blocks sent: first %d, retry %d", countThinking(f.requests[0].Messages), countThinking(f.requests[1].Messages))
	}
	if countThinking(a.Messages) != 1 {
		t.Fatal("the stored history lost its thinking; only the request should")
	}
	noted := false
	for _, e := range *evs {
		noted = noted || (e.Kind == EvNotice && strings.Contains(e.Text, "signature"))
	}
	if !noted {
		t.Fatal("no notice told the user")
	}
	if err := a.Run(context.Background(), "and again", nil); err != nil {
		t.Fatal(err)
	}
	if countThinking(f.requests[2].Messages) != 0 {
		t.Fatal("the next request of the session sent thinking again")
	}
}

// With nothing left to drop, or the switch off, the error is reported as is.
func TestSignatureRefusalWithoutThinkingOrSwitchOff(t *testing.T) {
	refuse := sigStatusErr{400, "Invalid `signature` in `thinking` block"}
	f := &fake{errs: []error{refuse, refuse}}
	a := &Agent{Provider: f, Model: "m"}
	if err := a.Run(context.Background(), "hi", nil); err == nil {
		t.Fatal("expected the refusal")
	}
	if len(f.requests) != 1 {
		t.Fatalf("requests = %d, a history with no thinking must not be retried", len(f.requests))
	}

	f = &fake{errs: []error{refuse}, responses: []*llm.Response{nil, text("x")}}
	a = &Agent{Provider: f, Model: "m", Messages: thinkingHistory(), Off: map[string]bool{"sigrecover": true}}
	if err := a.Run(context.Background(), "hi", nil); err == nil || len(f.requests) != 1 {
		t.Fatalf("switch off still retried: err=%v requests=%d", err, len(f.requests))
	}
}

// The tool loop in progress keeps its thinking first; only when that is
// refused too does everything go.
func TestSignatureRefusalEscalatesPriorThenAll(t *testing.T) {
	msgs := append(thinkingHistory(),
		llm.TextMessage(llm.RoleUser, "second"),
		llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{
			{Type: llm.BlockThinking, Text: "t2", Signature: "sig-2"},
			{Type: llm.BlockToolUse, ID: "t1", Name: "x", Input: []byte(`{}`)},
		}},
		llm.ToolResultMessage(llm.ToolResult("t1", "ok", false)),
	)
	prior, dropped := stripThinking(msgs, sigDropPrior)
	if !dropped || countThinking(prior) != 1 {
		t.Fatalf("prior: dropped=%v thinking=%d", dropped, countThinking(prior))
	}
	all, dropped := stripThinking(msgs, sigDropAll)
	if !dropped || countThinking(all) != 0 {
		t.Fatalf("all: dropped=%v thinking=%d", dropped, countThinking(all))
	}
	if countThinking(msgs) != 2 {
		t.Fatal("stripThinking changed its input")
	}
	// A message that was only thinking is dropped whole.
	only := []llm.Message{llm.TextMessage(llm.RoleUser, "q"), {Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockThinking, Text: "t", Signature: "s"}}}, llm.TextMessage(llm.RoleUser, "r")}
	if out, _ := stripThinking(only, sigDropAll); len(out) != 2 {
		t.Fatalf("out = %+v", out)
	}
}
