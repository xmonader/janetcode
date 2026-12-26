package webui

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// asked records the requests the scripted provider answers.
type asked struct {
	llm.Provider
	reqs chan llm.Request
}

func (a asked) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	a.reqs <- req
	return a.Provider.Stream(ctx, req, emit)
}

// The page's /compact takes what to keep; a plain one is not forced, a
// focused one always writes the summary.
func TestCompactCommandWithAFocus(t *testing.T) {
	sum := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, `{"facts":["order 003, 001"]}`), StopReason: llm.StopEndTurn}
	ts, ag := testApp(t, sum)
	defer ts.Close()
	reqs := make(chan llm.Request, 4)
	ag.Provider = asked{ag.Provider, reqs}
	ag.Messages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "fix the migrations"),
		llm.TextMessage(llm.RoleAssistant, "done"),
	}
	if code, out := postChoice(t, ts.URL+"/api/command", map[string]string{"text": "/compact keep the migration order"}); code != http.StatusOK {
		t.Fatal(code, out)
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(sent(ag), "order 003, 001"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no summary: %s", sent(ag))
		}
	}
	msgs := (<-reqs).Messages
	if got := msgs[len(msgs)-1].Text(); !strings.Contains(got, "keep the migration order\n") {
		t.Fatalf("instruction: %s", got)
	}
}
