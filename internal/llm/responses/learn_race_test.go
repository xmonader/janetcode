package responses

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Two subagents' first calls are refused for the same parameter at once.
// Only the first refusal is news, but both requests were built before it,
// so both are resent.
func TestCallsRefusedTogetherAreAllResent(t *testing.T) {
	var both sync.WaitGroup
	both.Add(2)
	refuse := func(w http.ResponseWriter) {
		both.Done()
		both.Wait()
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'reasoning.effort' is not supported with this model."}}`)
	}
	ok := events(`{"type":"response.output_text.delta","output_index":0,"delta":"hi"}`, `{"type":"response.completed","response":{"status":"completed"}}`)
	p, _ := newTest(t, refuse, refuse, ok, ok)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = p.ForTask().Stream(context.Background(), llm.Request{Model: "gpt-4.1", Effort: "high", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("call %d: %v", i, err)
		}
	}
}
