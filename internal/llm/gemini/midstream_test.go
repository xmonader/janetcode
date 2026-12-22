package gemini

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Gemini reports an overload inside an open stream as an error frame. It
// carried its code only as text, so the retry policy could not judge it
// and the turn ended.
func TestAFailureInsideTheStreamIsRetried(t *testing.T) {
	part := func(id string) string {
		return `{"candidates":[{"content":{"parts":[{"text":"text of ` + id + `"},{"functionCall":{"id":"` + id + `","name":"bash","args":{}}}]}}]}`
	}
	for _, failure := range []string{
		`{"error":{"code":503,"message":"The model is overloaded.","status":"UNAVAILABLE"}}`,
		`{"error":{"code":500,"message":"An internal error has occurred.","status":"INTERNAL"}}`,
	} {
		p, s := newTest(t,
			frames(part("first"), failure),
			frames(part("second"), `{"candidates":[{"finishReason":"STOP"}]}`),
		)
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

// A refusal of the request itself stays final, and now has a status.
func TestARefusalInsideTheStreamIsFinalAndKeepsItsStatus(t *testing.T) {
	p, s := newTest(t, frames(`{"error":{"code":400,"message":"Request contains an invalid argument.","status":"INVALID_ARGUMENT"}}`))
	_, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "x")}}, nil)
	var se llm.StatusError
	if len(s.bodies) != 1 || !errors.As(err, &se) || se.HTTPStatus() != 400 || !strings.Contains(err.Error(), "invalid argument") {
		t.Fatalf("requests = %d err = %v", len(s.bodies), err)
	}
}
