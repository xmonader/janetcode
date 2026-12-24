package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// rewriteTransport sends every request to the test server whatever host
// the provider's base URL names, so a provider can be built as OpenRouter
// without leaving the machine.
type rewriteTransport struct{ to *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = rt.to.Scheme, rt.to.Host
	return http.DefaultTransport.RoundTrip(r)
}

// sentBody streams one request through a provider whose base URL is base
// and returns the raw JSON body the server received.
func sentBody(t *testing.T, base, effort string) map[string]json.RawMessage {
	t.Helper()
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	p, err := New(Config{BaseURL: base, APIKey: "k", MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	p.http = &http.Client{Transport: rewriteTransport{u}}
	req := llm.Request{Model: "m", Effort: effort, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	if _, err := p.Stream(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body %q: %v", raw, err)
	}
	return body
}

func TestOpenRouterSendsReasoningEffort(t *testing.T) {
	for _, tier := range llm.EffortTiers {
		body := sentBody(t, "https://openrouter.ai/api/v1", tier)
		want := `{"effort":"` + tier + `"}`
		if got := string(body["reasoning"]); got != want {
			t.Errorf("tier %s: reasoning = %q, want %q", tier, got, want)
		}
	}
	if _, ok := sentBody(t, "https://openrouter.ai/api/v1", "")["reasoning"]; ok {
		t.Error("empty tier must send no reasoning field")
	}
}

func TestOtherHostsNeverGetReasoning(t *testing.T) {
	for _, base := range []string{
		"https://api.openai.com/v1",
		"https://dashscope.aliyuncs.com/compatible-mode/v1",
		"http://localhost:11434/v1",
		"https://openrouter.ai.evil.example/v1",
		"https://evil.example/openrouter.ai/v1",
	} {
		if _, ok := sentBody(t, base, "high")["reasoning"]; ok {
			t.Errorf("%s: reasoning field was sent", base)
		}
	}
}

func TestEffortAwareOnlyForOpenRouter(t *testing.T) {
	mk := func(base string) *Provider {
		p, err := New(Config{BaseURL: base, APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if !llm.HonoursEffort(mk("https://openrouter.ai/api/v1"), "m") {
		t.Error("openrouter should honour effort")
	}
	if llm.HonoursEffort(mk("https://api.openai.com/v1"), "m") {
		t.Error("api.openai.com must not claim to honour effort")
	}
	// The tier is part of OpenRouter's cache key for some models, so the
	// agent must not move it on its own.
	if llm.EffortChangeKeepsCache(mk("https://openrouter.ai/api/v1")) {
		t.Error("openrouter must not claim a cache-neutral effort")
	}
}
