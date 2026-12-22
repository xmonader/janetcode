package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// Subagents share what the provider has learned about its server, and
// their first calls go out together. Each is refused for the same
// parameter, but only the first refusal taught anything new, so the
// others were reported as final instead of being resent the learned way.
func TestCallsRefusedTogetherAreAllResent(t *testing.T) {
	const calls = 4
	for _, tc := range []struct{ name, param, refusal string }{
		{"unknown parameter", "stream_options", "Unknown parameter: stream_options"},
		{"output limit", `"max_tokens":32000`, "max_tokens is too large: this model supports at most 8192"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			refused, all := 0, make(chan struct{})
			var limits []int
			p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(raw), tc.param) {
					var body struct {
						MaxTokens int `json:"max_tokens"`
					}
					_ = json.Unmarshal(raw, &body)
					mu.Lock()
					limits = append(limits, body.MaxTokens)
					mu.Unlock()
					io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
					return
				}
				mu.Lock()
				if refused++; refused == calls {
					close(all)
				}
				mu.Unlock()
				<-all // every call is on the wire before any is refused
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": tc.refusal}})
			})
			errs := make([]error, calls)
			var wg sync.WaitGroup
			for i := range calls {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, errs[i] = p.ForTask().Stream(context.Background(), llm.Request{Model: "m", MaxTokens: 32000, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
				}()
			}
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Errorf("call %d: %v", i, err)
				}
			}
			want := 32000
			if tc.name == "output limit" {
				want = 8192
			}
			if slices.ContainsFunc(limits, func(n int) bool { return n != want }) {
				t.Errorf("resent with output limits %v, want %d each", limits, want)
			}
		})
	}
}

// The limit a refusal is about is the one its own request asked for, not
// the one some other call sent in the meantime.
func TestAnOutputLimitRefusalIsReadAgainstItsOwnRequest(t *testing.T) {
	arrived, small := make(chan struct{}), make(chan struct{})
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"max_tokens":32000`) {
			close(arrived)
			<-small
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"max_tokens is too large: this model supports at most 8192"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	})
	req := llm.Request{Model: "m", MaxTokens: 32000, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	done := make(chan error, 1)
	go func() { _, err := p.ForTask().Stream(context.Background(), req, nil); done <- err }()
	<-arrived
	req.MaxTokens = 100
	_, err := p.ForTask().Stream(context.Background(), req, nil)
	close(small)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the large call: %v", err)
	}
}
