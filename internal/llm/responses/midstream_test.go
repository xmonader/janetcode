package responses

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// An overload reported inside the stream ended the turn, although
// streamError marks it as worth another attempt. The whole request is
// resent: what the dead attempt streamed is discarded, and its call is not
// in the answer beside the one the retry makes.
func TestAFailureInsideTheStreamIsRetried(t *testing.T) {
	call := func(id string) []string {
		return []string{
			`{"type":"response.output_text.delta","output_index":0,"delta":"text of ` + id + `"}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"` + id + `","name":"bash"}}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"` + id + `","name":"bash","arguments":"{}"}}`,
		}
	}
	for _, failure := range []string{
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"overloaded, try again"}}}`,
		`{"type":"error","code":"server_error","message":"overloaded, try again"}`,
	} {
		p, s := newTest(t,
			events(append(call("first"), failure)...),
			events(append(call("second"), `{"type":"response.completed","response":{"status":"completed"}}`)...),
		)
		// What a front end shows: deltas add up, a discard clears them.
		shown := ""
		resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "x")}}, func(e llm.Event) {
			switch e.Type {
			case llm.EventTextDelta:
				shown += e.Text
			case llm.EventStreamDiscard:
				shown = ""
			}
		})
		if err != nil || len(s.bodies) != 2 {
			t.Fatalf("requests = %d err = %v", len(s.bodies), err)
		}
		calls := resp.Message.ToolUses()
		if len(calls) != 1 || calls[0].ID != "second" || resp.Message.Text() != "text of second" || shown != "text of second" {
			t.Fatalf("calls = %+v text = %q shown = %q, want the retry's alone", calls, resp.Message.Text(), shown)
		}
	}
}

// An exhausted account says so with a rate-limit code as well; waiting
// does not refill it.
func TestAnExhaustedAccountInsideTheStreamIsFinal(t *testing.T) {
	p, s := newTest(t, events(`{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"You exceeded your current quota"}}}`))
	if _, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "x")}}, nil); err == nil || len(s.bodies) != 1 {
		t.Fatalf("requests = %d err = %v, want one refusal", len(s.bodies), err)
	}
}
