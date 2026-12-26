package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

func sse(lines ...string) string {
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString("data: " + l + "\n\n")
	}
	sb.WriteString("data: [DONE]\n\n")
	return sb.String()
}

func newTestProvider(t *testing.T, handler http.HandlerFunc) *Provider {
	return newTestProviderWith(t, Config{MaxRetries: 2}, handler)
}

// newTestProviderWith is newTestProvider with the rest of cfg kept; the
// base URL and key are the test server's either way.
func newTestProviderWith(t *testing.T, cfg Config, handler http.HandlerFunc) *Provider {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg.BaseURL, cfg.APIKey = srv.URL+"/v1/", "k"
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewRequiresKey(t *testing.T) {
	if _, err := New(Config{}); err != llm.ErrNoAPIKey {
		t.Fatalf("err = %v", err)
	}
}

func TestStreamTextAndToolCalls(t *testing.T) {
	var gotBody wireRequest
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(
			`{"choices":[{"delta":{"reasoning_content":"think"}}]}`,
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"a.go\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":4},"cost":0.00123}}`,
		))
	})
	req := llm.Request{
		Model:  "m",
		System: "sys",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "hi"),
			{Role: llm.RoleAssistant, Blocks: []llm.Block{
				{Type: llm.BlockText, Text: "ok"},
				{Type: llm.BlockToolUse, ID: "c0", Name: "bash", Input: json.RawMessage(`{"command":"pwd"}`)},
			}},
			llm.ToolResultMessage(llm.ToolResult("c0", "/tmp", false), llm.ToolResult("c1", "boom", true)),
		},
		Tools:     []llm.ToolDef{{Name: "bash", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 100,
	}
	var events []llm.Event
	resp, err := p.Stream(context.Background(), req, func(e llm.Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	// Request mapping.
	roles := []string{}
	for _, m := range gotBody.Messages {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool,tool" {
		t.Fatalf("roles = %v", roles)
	}
	if gotBody.Messages[2].ToolCalls[0].Function.Arguments != `{"command":"pwd"}` {
		t.Fatalf("tool_calls = %+v", gotBody.Messages[2].ToolCalls)
	}
	if gotBody.Messages[4].Content != "Error: boom" || gotBody.Messages[4].ToolCallID != "c1" {
		t.Fatalf("tool msg = %+v", gotBody.Messages[4])
	}
	if !gotBody.Stream || gotBody.StreamOptions == nil || !gotBody.StreamOptions.IncludeUsage || gotBody.MaxTokens != 100 {
		t.Fatalf("stream opts wrong: %+v", gotBody)
	}
	if len(gotBody.Tools) != 1 || gotBody.Tools[0].Function.Name != "bash" {
		t.Fatalf("tools = %+v", gotBody.Tools)
	}
	// Response mapping.
	if resp.StopReason != llm.StopToolUse {
		t.Fatalf("stop = %s", resp.StopReason)
	}
	if resp.Usage != (llm.Usage{InputTokens: 6, OutputTokens: 5, CacheReadTokens: 4, CostUSD: 0.00123}) {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	blocks := resp.Message.Blocks
	if len(blocks) != 4 {
		t.Fatalf("blocks = %+v", blocks)
	}
	if blocks[0].Type != llm.BlockThinking || blocks[0].Text != "think" {
		t.Errorf("thinking = %+v", blocks[0])
	}
	if blocks[1].Type != llm.BlockText || blocks[1].Text != "Hello" {
		t.Errorf("text = %+v", blocks[1])
	}
	if blocks[2].ID != "call_1" || blocks[2].Name != "read_file" || string(blocks[2].Input) != `{"path":"a.go"}` {
		t.Errorf("tool0 = %+v", blocks[2])
	}
	if blocks[3].ID != "call_2" || string(blocks[3].Input) != `{"command":"ls"}` {
		t.Errorf("tool1 = %+v", blocks[3])
	}
	// Events: deltas streamed and tool starts/ends emitted.
	var text string
	starts, ends := 0, 0
	for _, e := range events {
		switch e.Type {
		case llm.EventTextDelta:
			text += e.Text
		case llm.EventToolUseStart:
			starts++
		case llm.EventToolUseEnd:
			ends++
		}
	}
	if text != "Hello" || starts != 2 || ends != 2 {
		t.Fatalf("events: text=%q starts=%d ends=%d", text, starts, ends)
	}
}

func TestStreamFinishLengthAndNoTools(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"x"},"finish_reason":"length"}]}`))
	})
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != llm.StopMaxTokens || resp.Message.Text() != "x" {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestHTTPErrorAndRetry(t *testing.T) {
	var calls int32
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"slow down"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	})
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil || resp.Message.Text() != "ok" || atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}

	p = newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		io.WriteString(w, `{"error":{"message":"bad key sk-live-echoed"}}`)
	})
	_, err = p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	ae, ok := err.(*APIError)
	// A proxy can echo the request's API key into a 401 body, so the body
	// is dropped and only the status speaks.
	if !ok || ae.Status != 401 || ae.Message != "Unauthorized" || strings.Contains(err.Error(), "sk-live-echoed") {
		t.Fatalf("err = %v", err)
	}
}

// A verbose 400 keeps its parameter complaint reachable for dialect
// learning even though the display message is capped, and an oversized
// body cannot flood the transcript.
func TestErrorBodyBoundedButLearnable(t *testing.T) {
	pad := strings.Repeat("word ", 120) // 600 runes of padding
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"`+pad+` Please switch to max_completion_tokens instead of max_tokens."}}`)
	})
	_, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	ae, ok := err.(*APIError)
	if !ok || ae.Status != 400 {
		t.Fatalf("err = %v", err)
	}
	if runes := len([]rune(ae.Message)); runes > 301 {
		t.Fatalf("message not capped: %d runes", runes)
	}
	if !p.dialect.useMaxCompletion {
		t.Fatal("dialect hint past the display cap was lost")
	}
}

// Arguments that are not JSON no longer fail the turn: a dropped bracket is
// mended, anything else reaches the agent wrapped so the model can be told,
// and a call cut off at the output limit is never mended.
func TestInvalidToolJSONAndEmptyStream(t *testing.T) {
	call := func(args, finish string) *llm.Response {
		t.Helper()
		body, _ := json.Marshal(args)
		p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, sse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"bash","arguments":`+string(body)+`}}]},"finish_reason":"`+finish+`"}]}`))
		})
		resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
		if err != nil {
			t.Fatalf("args %s: %v", args, err)
		}
		return resp
	}
	if got := string(call(`{oops`, "tool_calls").Message.ToolUses()[0].Input); got != string(llm.InvalidArguments(`{oops`)) {
		t.Errorf("unrepairable args = %s", got)
	}
	if got := string(call(`{"cmd":["ls"}`, "tool_calls").Message.ToolUses()[0].Input); got != `{"cmd":["ls"]}` {
		t.Errorf("dropped bracket not mended: %s", got)
	}
	cut := call(`{"cmd":["ls"`, "length")
	if cut.StopReason != llm.StopMaxTokens {
		t.Errorf("stop = %v, want max tokens", cut.StopReason)
	}
	if _, bad := llm.UnparsedArguments(cut.Message.ToolUses()[0].Input); !bad {
		t.Errorf("cut-off args were mended: %s", cut.Message.ToolUses()[0].Input)
	}
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {})
	if _, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil); err == nil {
		t.Fatal("expected error for empty stream")
	}
}

func TestContextCancelDuringStream(t *testing.T) {
	block := make(chan struct{})
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-block
	})
	defer close(block)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { cancel() }()
	_, err := p.Stream(ctx, llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err == nil {
		t.Fatal("expected error on cancel")
	}
}

// A server that rejects prompt_cache_key must be worked around on the same
// turn, like every other quirk: learning the flag and then failing loses
// the user's turn to a 400 the code knows how to survive.
func TestDialectDropsPromptCacheKey(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		if b["prompt_cache_key"] != nil {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"Unrecognized request argument supplied: prompt_cache_key"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{BaseURL: srv.URL + "/v1/", APIKey: "k", MaxRetries: 2, CacheKey: "sess-1"})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "m", MaxTokens: 50, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	resp, err := p.Stream(context.Background(), req, nil)
	if err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("err=%v resp=%+v", err, resp)
	}
	if len(bodies) != 2 {
		t.Fatalf("expected the request to be resent without the key, got %d attempts", len(bodies))
	}
	if bodies[1]["prompt_cache_key"] != nil {
		t.Fatalf("the resend still carries the rejected key: %v", bodies[1])
	}
	// Learned: the next call goes straight through without it.
	bodies = nil
	if _, err := p.Stream(context.Background(), req, nil); err != nil || len(bodies) != 1 {
		t.Fatalf("err=%v attempts=%d", err, len(bodies))
	}
}

// Working out the server's dialect must not eat the retry budget: the
// corrections are not failures, and a server with a couple of quirks would
// otherwise have nothing left for the first transient error after them.
func TestDialectNegotiationDoesNotSpendRetries(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		attempts++
		reject := func(msg string) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"`+msg+`"}}`)
		}
		switch {
		case b["max_tokens"] != nil:
			reject("Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.")
		case b["stream_options"] != nil:
			reject("Unrecognized request argument supplied: stream_options")
		case attempts == 3:
			// Two corrections done; now one transient failure, which the
			// single configured retry has to cover.
			w.WriteHeader(503)
			io.WriteString(w, `{"error":{"message":"upstream hiccup"}}`)
		default:
			io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{BaseURL: srv.URL + "/v1/", APIKey: "k", MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "m", MaxTokens: 50, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	resp, err := p.Stream(context.Background(), req, nil)
	if err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("err=%v after %d attempts", err, attempts)
	}
}

func TestDialectFallbacks(t *testing.T) {
	var bodies []map[string]any
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		switch {
		case b["max_tokens"] != nil:
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`)
		case b["stream_options"] != nil:
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"Unrecognized request argument supplied: stream_options"}}`)
		default:
			io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
		}
	})
	req := llm.Request{Model: "m", MaxTokens: 50, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	resp, err := p.Stream(context.Background(), req, nil)
	if err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("err=%v resp=%+v", err, resp)
	}
	if len(bodies) != 3 {
		t.Fatalf("expected 3 attempts, got %d", len(bodies))
	}
	if bodies[1]["max_completion_tokens"].(float64) != 50 || bodies[1]["max_tokens"] != nil {
		t.Fatalf("second attempt = %v", bodies[1])
	}
	if bodies[2]["stream_options"] != nil {
		t.Fatalf("third attempt still has stream_options: %v", bodies[2])
	}
	// Learned quirks persist: the next call goes straight through.
	bodies = nil
	if _, err := p.Stream(context.Background(), req, nil); err != nil || len(bodies) != 1 {
		t.Fatalf("err=%v attempts=%d", err, len(bodies))
	}
	// An unrelated 400 is not retried.
	p2 := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"model not found"}}`)
	})
	if _, err := p2.Stream(context.Background(), req, nil); err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildRequestImages(t *testing.T) {
	w, err := buildRequest(llm.Request{Model: "m", Messages: []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "what is this"},
			{Type: llm.BlockImage, MediaType: "image/png", Data: "AAAA"},
		}},
		llm.TextMessage(llm.RoleUser, "plain"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(w.Messages)
	want := `[{"role":"user","content":[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]},{"role":"user","content":"plain"}]`
	if string(raw) != want {
		t.Fatalf("messages = %s", raw)
	}
}

func TestKeyRotationAndListModels(t *testing.T) {
	var keysSeen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path == "/v1/models" {
			if key != "k2" {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":{"message":"bad key"}}`)
				return
			}
			io.WriteString(w, `{"data":[{"id":"zeta","context_length":32000,"pricing":{"prompt":"0.00000015","completion":"0.0000006","input_cache_read":"0.00000005"}},{"id":"alpha","name":"Alpha","top_provider":{"context_length":8192,"max_completion_tokens":1024},"pricing":{"prompt":"-1","completion":"-1"}}]}`)
			return
		}
		keysSeen = append(keysSeen, key)
		switch key {
		case "k1":
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"usage allocated quota exceeded"}}`)
		case "k2":
			io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
		default:
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"bad key"}}`)
		}
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "k1", APIKeys: []string{"k1", " k2 ", ""}, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	if p.Keys() != 2 {
		t.Fatalf("keys = %d (dedupe and trim)", p.Keys())
	}
	req := llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	resp, err := p.Stream(context.Background(), req, nil)
	if err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	if strings.Join(keysSeen, ",") != "k1,k2" {
		t.Fatalf("keys tried = %v; the second key should be used right after the quota error", keysSeen)
	}
	// The working key stays current for later requests and model listing.
	keysSeen = nil
	if _, err := p.Stream(context.Background(), req, nil); err != nil || strings.Join(keysSeen, ",") != "k2" {
		t.Fatalf("second call keys = %v err = %v", keysSeen, err)
	}
	models, err := p.ListModels(context.Background())
	if err == nil && len(models) == 2 {
		if a, z := models[0], models[1]; a.ContextWindow != 8192 || a.MaxOutput != 1024 || a.Price != nil || z.ContextWindow != 32000 || z.Price == nil || z.Price.Input != 0.15 || z.Price.Output != 0.6 || z.Price.CacheRead != 0.05 {
			t.Fatalf("metadata: alpha=%+v zeta=%+v", a, z)
		}
	}
	if err != nil || len(models) != 2 || models[0].ID != "alpha" || models[0].Name != "Alpha" || models[1].ID != "zeta" {
		t.Fatalf("models = %+v err = %v", models, err)
	}
	// A single key never loops: the 401 comes straight back (its body is
	// dropped, so only the status text speaks).
	single, _ := New(Config{BaseURL: srv.URL + "/v1", APIKey: "k9", MaxRetries: 1})
	if _, err := single.Stream(context.Background(), req, nil); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Fatalf("single key err = %v", err)
	}
}

func TestLocalServerNeedsNoKey(t *testing.T) {
	var auth string
	var gotAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, gotAuth = r.Header.Get("Authorization"), r.Header.Get("Authorization") != ""
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"llama3"}]}`))
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL}) // httptest listens on 127.0.0.1
	if err != nil {
		t.Fatal(err)
	}
	models, err := p.ListModels(context.Background())
	if err != nil || len(models) != 1 || models[0].ID != "llama3" {
		t.Fatalf("models = %v, %v", models, err)
	}
	if gotAuth {
		t.Fatalf("sent Authorization %q without a key", auth)
	}
	if _, err := New(Config{BaseURL: "https://api.example.com/v1"}); err != llm.ErrNoAPIKey {
		t.Fatalf("remote without key: err = %v", err)
	}
}

// A listing larger than the error-body cap still parses in full: the
// ai02 broker's 524 models are ~1.0 MB, and reading that through
// MaxErrorBodyRead cut the JSON mid-string, so every listing failed.
func TestListModelsBeyondErrorBodyCap(t *testing.T) {
	const n = 600
	pad := strings.Repeat("x", 1900)
	var b strings.Builder
	b.WriteString(`{"data":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":"model-%03d","name":"%s"}`, i, pad)
	}
	b.WriteString(`]}`)
	if b.Len() <= llm.MaxErrorBodyRead {
		t.Fatalf("listing is %d bytes; this test needs more than %d", b.Len(), llm.MaxErrorBodyRead)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, b.String())
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != n {
		t.Fatalf("models = %d, want %d", len(models), n)
	}
	if first, last := models[0].ID, models[n-1].ID; first != "model-000" || last != "model-599" {
		t.Fatalf("first/last = %q/%q", first, last)
	}
}

func TestDeadKeyIsSkippedOnLaterRequests(t *testing.T) {
	var keysSeen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		keysSeen = append(keysSeen, key)
		if key == "dead" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"invalid api key"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL + "/v1", APIKeys: []string{"dead", "live"}, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	for i := 0; i < 3; i++ {
		if _, err := p.Stream(context.Background(), req, nil); err != nil {
			t.Fatal(err)
		}
	}
	// The rejected key is tried once, then skipped for an hour.
	if strings.Join(keysSeen, ",") != "dead,live,live,live" {
		t.Fatalf("keys tried = %v", keysSeen)
	}
}

func TestEmbed(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(404)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}]}`)
	}))
	defer srv.Close()
	p, err := New(Config{APIKeys: []string{"k"}, BaseURL: srv.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	vecs, err := p.Embed(context.Background(), "emb", []string{"a", "b"})
	if err != nil || len(vecs) != 2 || vecs[0][0] != 1 || vecs[1][1] != 1 {
		t.Fatalf("vecs=%v err=%v", vecs, err)
	}
	if got["model"] != "emb" || len(got["input"].([]any)) != 2 {
		t.Fatalf("request = %v", got)
	}
	if _, err := p.Embed(context.Background(), "emb", []string{"a", "b", "c"}); err == nil {
		t.Fatal("count mismatch accepted")
	}
}

func TestCacheableURLAndDashScopeHeader(t *testing.T) {
	if !cacheableURL("https://coding-intl.dashscope.aliyuncs.com/v1") || !cacheableURL("https://openrouter.ai/api/v1") {
		t.Fatal("dashscope and openrouter must be cacheable")
	}
	if cacheableURL("http://127.0.0.1:11434/v1") || cacheableURL("https://api.openai.com/v1") {
		t.Fatal("local and openai.com must not get cache_control arrays")
	}
	h := extraHeaders("https://coding-intl.dashscope.aliyuncs.com/v1")
	if h["X-DashScope-CacheControl"] != "enable" {
		t.Fatalf("dashscope header = %v", h)
	}
	if extraHeaders("https://openrouter.ai/api/v1") != nil {
		t.Fatal("openrouter should not get the DashScope header")
	}
}

func TestApplyCacheBreakpoints(t *testing.T) {
	req := llm.Request{
		Model:  "qwen3.7-plus",
		System: "you are a coding agent\n\n# Environment\n- Working directory: /tmp/eval-abc\n",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "first"),
			llm.TextMessage(llm.RoleAssistant, "ok"),
			llm.TextMessage(llm.RoleUser, "tail that changes"),
		},
		Tools: []llm.ToolDef{{Name: "bash", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	w, err := buildRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	applyCacheBreakpoints(&w)
	sys, ok := w.Messages[0].Content.([]wirePart)
	if !ok || len(sys) != 2 {
		t.Fatalf("system should split static/env: %#v", w.Messages[0].Content)
	}
	if sys[0].CacheControl == nil || sys[0].CacheControl.Type != "ephemeral" || strings.Contains(sys[0].Text, "Working directory") {
		t.Fatalf("static system block = %#v", sys[0])
	}
	if sys[1].CacheControl != nil || !strings.Contains(sys[1].Text, "Working directory") {
		t.Fatalf("env block must be uncached: %#v", sys[1])
	}
	if w.Tools[0].CacheControl == nil || w.Tools[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("last tool must be marked: %+v", w.Tools[0])
	}
	mid, ok := w.Messages[2].Content.([]wirePart) // assistant, not the tail user
	if !ok || mid[0].CacheControl == nil {
		t.Fatalf("stable prefix breakpoint missing: %+v", w.Messages)
	}
	// The tail is not marked, and it is not rewritten either: only the
	// messages that carry a breakpoint become content parts.
	if s, ok := w.Messages[3].Content.(string); !ok || s != "tail that changes" {
		t.Fatalf("tail must be left as it was: %#v", w.Messages[3].Content)
	}
}

func TestDashScopeStreamSendsCacheHeaderAndBreakpoints(t *testing.T) {
	var gotHeader string
	var gotBody wireRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-DashScope-CacheControl")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{BaseURL: srv.URL + "/dashscope/v1", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Stream(context.Background(), llm.Request{
		Model:    "qwen3.7-plus",
		System:   "sys",
		Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotHeader != "enable" {
		t.Fatalf("header = %q", gotHeader)
	}
	sys, _ := gotBody.Messages[0].Content.([]any)
	if len(sys) == 0 {
		t.Fatalf("system content not array: %#v", gotBody.Messages[0].Content)
	}
}

func TestRequestCarriesTheSchema(t *testing.T) {
	w, err := buildRequest(llm.Request{
		Model: "m", MaxTokens: 10,
		Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")},
		Schema:   &llm.Schema{Name: "working_memory", Strict: true, JSON: json.RawMessage(`{"type":"object"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if w.ResponseFormat == nil || w.ResponseFormat.Type != "json_schema" {
		t.Fatalf("response_format = %+v", w.ResponseFormat)
	}
	if w.ResponseFormat.JSONSchema.Name != "working_memory" || !w.ResponseFormat.JSONSchema.Strict {
		t.Fatalf("json_schema = %+v", w.ResponseFormat.JSONSchema)
	}
	// Without a schema the field is absent, so a server that has never
	// heard of it sees the request it saw before.
	plain, _ := buildRequest(llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}})
	if plain.ResponseFormat != nil {
		t.Fatalf("unrequested response_format: %+v", plain.ResponseFormat)
	}
	b, _ := json.Marshal(plain)
	if strings.Contains(string(b), "response_format") {
		t.Fatalf("field serialised anyway: %s", b)
	}
}

// A server that rejects the field is learned from and the call is retried
// without it, since the reply is parsed either way.
func TestLearnDialectDropsJSONSchema(t *testing.T) {
	p := &Provider{dialect: &dialect{}}
	w := wireRequest{ResponseFormat: &wireResponseFormat{Type: "json_schema"}}
	if got := p.applyDialect(w); got.ResponseFormat == nil {
		t.Fatal("dropped before the server complained")
	}
	if !p.learnDialect(&APIError{Status: 400, Message: "unknown parameter: response_format"}) {
		t.Fatal("the complaint was not recognised")
	}
	if got := p.applyDialect(w); got.ResponseFormat != nil {
		t.Fatalf("still sent after learning: %+v", got.ResponseFormat)
	}
	// Learning it once is enough; the same complaint does not loop.
	if p.learnDialect(&APIError{Status: 400, Message: "unknown parameter: response_format"}) {
		t.Fatal("retried a second time for the same reason")
	}
}

// TestReadStreamSeparatesToolCallsWithoutIndex reproduces a real failure:
// a provider that streams two tool calls without an "index" field on the
// deltas had both of them accumulate into one, producing the tool name
// "read_fileedit_file" and two JSON objects glued together as its
// arguments. The whole turn died on it.
func TestReadStreamSeparatesToolCallsWithoutIndex(t *testing.T) {
	// Each chunk carries one tool-call delta and no index, which is what
	// made the old position-in-chunk fallback collapse them.
	chunks := []string{
		`{"choices":[{"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"a.go\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"id":"call_b","type":"function","function":{"name":"edit_file","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":\"b.go\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString("data: " + c + "\n\n")
	}
	b.WriteString("data: [DONE]\n\n")

	resp, err := readStream(strings.NewReader(b.String()), nil, func(llm.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	uses := resp.Message.ToolUses()
	if len(uses) != 2 {
		t.Fatalf("got %d tool calls, want 2: %+v", len(uses), uses)
	}
	if uses[0].Name != "read_file" || string(uses[0].Input) != `{"path":"a.go"}` {
		t.Fatalf("first call is %q %s", uses[0].Name, uses[0].Input)
	}
	if uses[1].Name != "edit_file" || string(uses[1].Input) != `{"path":"b.go"}` {
		t.Fatalf("second call is %q %s", uses[1].Name, uses[1].Input)
	}
	if uses[0].ID == uses[1].ID {
		t.Fatalf("both calls share the id %q", uses[0].ID)
	}
}

// TestReadStreamProviderQuirks drives the shapes real providers actually
// send. The tool-call merge bug was found by a benchmark failing, not by a
// test, so these are the neighbouring cases that would have failed the
// same way.
func TestReadStreamProviderQuirks(t *testing.T) {
	stream := func(chunks ...string) string {
		var b strings.Builder
		for _, c := range chunks {
			b.WriteString("data: " + c + "\n\n")
		}
		b.WriteString("data: [DONE]\n\n")
		return b.String()
	}
	type want struct {
		names []string
		args  []string
		text  string
	}
	cases := []struct {
		name   string
		chunks []string
		want   want
	}{{
		name: "two calls in one chunk, no index",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}},{"id":"b","function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file", "grep"}, args: []string{`{"path":"a"}`, `{"pattern":"x"}`}},
	}, {
		name: "indices arrive out of order",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","function":{"name":"grep","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"pattern\":\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		// The index decides the order, not the order the deltas arrived in.
		want: want{names: []string{"read_file", "grep"}, args: []string{`{"path":"a"}`, `{"pattern":"x"}`}},
	}, {
		name: "no ids at all, name then arguments",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"function":{"name":"read_file"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file", "grep"}, args: []string{`{"path":"a"}`, `{"pattern":"x"}`}},
	}, {
		name: "a function name split across deltas",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read_"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file"}, args: []string{`{"path":"a"}`}},
	}, {
		// Two index-less calls opened in one chunk and continued in the
		// next. Only the id says which continuation belongs to which
		// call; by position, every one of them looks like a new call.
		name: "index-less calls continued by id",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"read_file","arguments":""}},{"id":"b","function":{"name":"grep","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"arguments":"{\"path\":"}},{"id":"b","function":{"arguments":"{\"pattern\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"arguments":"\"a\"}"}},{"id":"b","function":{"arguments":"\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file", "grep"}, args: []string{`{"path":"a"}`, `{"pattern":"x"}`}},
	}, {
		// The name resent whole on every delta of the call, the way some
		// providers send it. Appending gave "read_fileread_fileread_file".
		name: "the name is resent on every delta",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file"}, args: []string{`{"path":"a"}`}},
	}, {
		// The same thing one step at a time: the name grows from the
		// front instead of arriving in fragments.
		name: "the name is resent as it grows",
		chunks: []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_fi"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file"}, args: []string{`{"path":"a"}`}},
	}, {
		name: "text alongside a tool call",
		chunks: []string{
			`{"choices":[{"delta":{"content":"Let me look. "}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		want: want{names: []string{"read_file"}, args: []string{`{"path":"a"}`}, text: "Let me look. "},
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := readStream(strings.NewReader(stream(tc.chunks...)), nil, func(llm.Event) {})
			if err != nil {
				t.Fatalf("readStream: %v", err)
			}
			uses := resp.Message.ToolUses()
			if len(uses) != len(tc.want.names) {
				t.Fatalf("got %d calls, want %d: %+v", len(uses), len(tc.want.names), uses)
			}
			for i, u := range uses {
				if u.Name != tc.want.names[i] {
					t.Errorf("call %d is %q, want %q", i, u.Name, tc.want.names[i])
				}
				if string(u.Input) != tc.want.args[i] {
					t.Errorf("call %d args %s, want %s", i, u.Input, tc.want.args[i])
				}
				if u.ID == "" {
					t.Errorf("call %d has no id; a tool result cannot be matched to it", i)
				}
			}
			if tc.want.text != "" && resp.Message.Text() != tc.want.text {
				t.Errorf("text %q, want %q", resp.Message.Text(), tc.want.text)
			}
		})
	}
}

// TestReadStreamHostileFrames covers two failure shapes found by reading
// other harnesses' scar tissue: a provider that reuses index 0 for a
// second, different tool call, and an empty SSE data frame used as a
// keep-alive. Both are reported to kill turns in the wild.
func TestReadStreamHostileFrames(t *testing.T) {
	t.Run("index 0 reused for a second call", func(t *testing.T) {
		s := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]}}]}` + "\n\n" +
			"data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_b","function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]}}]}` + "\n\n" +
			"data: " + `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" +
			"data: [DONE]\n\n"
		resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
		if err != nil {
			t.Fatalf("readStream: %v", err)
		}
		uses := resp.Message.ToolUses()
		if len(uses) != 2 {
			t.Fatalf("got %d calls, want 2 (the second reused index 0): %+v", len(uses), uses)
		}
		if uses[0].Name != "read_file" || uses[1].Name != "grep" {
			t.Fatalf("got %q and %q", uses[0].Name, uses[1].Name)
		}
	})

	// A tool call whose name never arrived cannot be run, and going back
	// into the history as a tool_use with an empty name makes every later
	// turn invalid for the provider. It has to end the turn with a
	// readable reason instead.
	t.Run("a tool call with no function name is reported, not sent on", func(t *testing.T) {
		s := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"arguments":"{\"path\":\"a\"}"}}]}}]}` + "\n\n" +
			"data: " + `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" +
			"data: [DONE]\n\n"
		resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
		if err == nil {
			t.Fatalf("a nameless call was accepted: %+v", resp.Message.Blocks)
		}
		if !strings.Contains(err.Error(), "no function name") {
			t.Fatalf("err = %v", err)
		}
	})

	// A delta that carried nothing at all is not a call and must not turn
	// the turn into a tool-use turn with no tools in it, which the agent
	// loop would answer with an empty results message.
	t.Run("an empty tool-call delta is dropped, not turned into a call", func(t *testing.T) {
		s := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{}}]}}]}` + "\n\n" +
			"data: " + `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}` + "\n\n" +
			"data: [DONE]\n\n"
		resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
		if err != nil {
			t.Fatalf("readStream: %v", err)
		}
		if uses := resp.Message.ToolUses(); len(uses) != 0 {
			t.Fatalf("got %d calls, want none: %+v", len(uses), uses)
		}
		if resp.StopReason != llm.StopEndTurn {
			t.Fatalf("stop = %q, want end_turn", resp.StopReason)
		}
	})

	// A server that answers with a plain JSON body, or a proxy that
	// answers with an HTML error page, used to come back as "empty stream
	// from server" with nothing to act on.
	t.Run("a body that is not SSE is quoted in the error", func(t *testing.T) {
		_, err := readStream(strings.NewReader("<html><body>502 Bad Gateway</body></html>\n"), nil, func(llm.Event) {})
		if err == nil || !strings.Contains(err.Error(), "502 Bad Gateway") {
			t.Fatalf("err = %v, want the body quoted", err)
		}
	})

	// SSE comments are keep-alives, not content, and must not be quoted
	// back as if the server had said something.
	t.Run("an SSE comment is a keep-alive", func(t *testing.T) {
		s := ": ping\n\n" +
			"data: " + `{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}` + "\n\n" +
			"data: [DONE]\n\n"
		resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
		if err != nil || resp.Message.Text() != "hi" {
			t.Fatalf("resp = %v, err = %v", resp, err)
		}
	})

	t.Run("empty data frame is a keep-alive, not a parse error", func(t *testing.T) {
		s := "data:\n\n" +
			"data: " + `{"choices":[{"delta":{"content":"hi"}}]}` + "\n\n" +
			"data:  \n\n" +
			"data: " + `{"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
			"data: [DONE]\n\n"
		resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
		if err != nil {
			t.Fatalf("an empty keep-alive frame must not fail the stream: %v", err)
		}
		if resp.Message.Text() != "hi" {
			t.Fatalf("text %q", resp.Message.Text())
		}
	})
}

// TestReadStreamWholeArgumentResend covers providers that resend the whole
// argument string on every delta instead of sending true deltas. Appending
// them yields {"path":"a"}{"path":"a"} and the turn dies, so a chunk that
// restarts a JSON value replaces what came before it.
func TestReadStreamWholeArgumentResend(t *testing.T) {
	s := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}` + "\n\n" +
		"data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a.go\"}"}}]}}]}` + "\n\n" +
		"data: " + `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" +
		"data: [DONE]\n\n"
	resp, err := readStream(strings.NewReader(s), nil, func(llm.Event) {})
	if err != nil {
		t.Fatalf("readStream: %v", err)
	}
	uses := resp.Message.ToolUses()
	if len(uses) != 1 {
		t.Fatalf("got %d calls", len(uses))
	}
	if got := string(uses[0].Input); got != `{"path":"a.go"}` {
		t.Fatalf("arguments %s — a resent whole value must replace, not append", got)
	}
}

// TestPromptCacheKey: a session's growing prefix must keep hitting the
// same cache shard, and the field must not be sent to servers that would
// reject it.
func TestPromptCacheKey(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://api.openai.com/v1", true},
		{"https://openrouter.ai/api/v1", true},
		{"http://localhost:11434/v1", false},
		{"https://coding-intl.dashscope.aliyuncs.com/v1", false},
	} {
		p, err := New(Config{BaseURL: tc.url, APIKey: "k"})
		if err != nil {
			t.Fatalf("%s: %v", tc.url, err)
		}
		if got := p.cfg.CacheKey != ""; got != tc.want {
			t.Errorf("%s: cache key present = %v, want %v", tc.url, got, tc.want)
		}
	}
	// Stable across calls within one provider, distinct between sessions.
	a, _ := New(Config{BaseURL: "https://api.openai.com/v1", APIKey: "k"})
	b, _ := New(Config{BaseURL: "https://api.openai.com/v1", APIKey: "k"})
	if a.cfg.CacheKey == "" || a.cfg.CacheKey == b.cfg.CacheKey {
		t.Fatalf("keys should exist and differ per session: %q %q", a.cfg.CacheKey, b.cfg.CacheKey)
	}
	// An explicit key wins.
	c, _ := New(Config{BaseURL: "https://api.openai.com/v1", APIKey: "k", CacheKey: "mine"})
	if c.cfg.CacheKey != "mine" {
		t.Fatalf("explicit key overridden: %q", c.cfg.CacheKey)
	}
}

// TestRetryableDistinguishesExhaustedFromThrottled: both arrive as 429,
// but retrying an exhausted account only buries the real reason under a
// backoff that was never going to help.
func TestRetryableDistinguishesExhaustedFromThrottled(t *testing.T) {
	for _, tc := range []struct {
		status int
		msg    string
		retry  bool
	}{
		{429, "Rate limit reached for gpt-4 in organization org-x", true},
		{429, "You exceeded your current quota, please check your plan and billing details", false},
		{429, "Your credit balance is too low to access the API", false},
		{429, "insufficient_quota", false},
		{529, "Overloaded", true},
		{503, "upstream unavailable", true},
		{400, "temperature must be between 0 and 2", false},
		{401, "invalid api key", false},
	} {
		err := &APIError{Status: tc.status, Message: tc.msg}
		if got := llm.Retryable(err); got != tc.retry {
			t.Errorf("status %d %q: retryable = %v, want %v", tc.status, tc.msg, got, tc.retry)
		}
	}
}

// TestRetryAnnouncesItself: a stalled call must not look like a slow one,
// so every backoff says what it is waiting for and for how long.
func TestRetryAnnouncesItself(t *testing.T) {
	var calls int32
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"slow down"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	})
	var status []string
	_, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, func(e llm.Event) {
		if e.Type == llm.EventStatus {
			status = append(status, e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(status) != 2 {
		t.Fatalf("status events = %v", status)
	}
	if !strings.HasPrefix(status[0], "retrying · ") || !strings.Contains(status[0], "rate limited") || !strings.Contains(status[0], " in ") {
		t.Fatalf("status[0] = %q", status[0])
	}
}

// A stream that goes quiet mid-answer must end as a failed call rather
// than hang the turn for as long as the process lives.
func TestStreamIdleWatchdog(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-release // never writes another frame
	}))
	defer srv.Close()
	defer close(release)
	p, err := New(Config{BaseURL: srv.URL + "/v1/", APIKey: "k", Limits: llm.StreamLimits{Idle: 50 * time.Millisecond, Max: -1}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if !errors.Is(err, llm.ErrStreamWatchdog) {
		t.Fatalf("err = %v, want a stalled-stream error", err)
	}
}

// A stream that keeps producing past the lifetime cap is still stopped.
func TestStreamLifetimeWatchdog(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			select {
			case <-release:
				return
			default:
			}
			if _, err := io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(5 * time.Millisecond)
		}
	}))
	defer srv.Close()
	defer close(release)
	p, err := New(Config{BaseURL: srv.URL + "/v1/", APIKey: "k", Limits: llm.StreamLimits{Idle: -1, Max: 80 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	var st *llm.StreamStalled
	if !errors.As(err, &st) || !st.Lifetime {
		t.Fatalf("err = %v, want the lifetime cap", err)
	}
}

// Text blocks of one user message are separate paragraphs: a harness note
// followed by the user's next prompt reached the model as
// "...stayed.Re-add a TestClipBytes...".
func TestBuildRequestSeparatesUserTextBlocks(t *testing.T) {
	w, err := buildRequest(llm.Request{Model: "m", Messages: []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "[harness] Later changes to the same files stayed.", Synthetic: true},
			{Type: llm.BlockText, Text: "Re-add a TestClipBytes"},
			{Type: llm.BlockText, Text: "ends in a newline\n"},
			{Type: llm.BlockText, Text: "last"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(w.Messages)
	want := `[{"role":"user","content":"[harness] Later changes to the same files stayed.\n\nRe-add a TestClipBytes\n\nends in a newline\n\nlast"}]`
	if string(raw) != want {
		t.Fatalf("messages = %s", raw)
	}
}

// A server rejects cache_control either because it does not know the
// field or because it will not take array content at all. The message
// cannot tell which, so the fallback has to put the request back exactly
// as it was before the breakpoints went on — markers gone and every
// text-only message a plain string again, the split system prompt
// included. Leaving an array behind left a server of the second kind
// refusing every request for the rest of the session.
func TestStripCacheControlRestoresThePlainRequest(t *testing.T) {
	req := llm.Request{
		Model:  "qwen3.7-plus",
		System: "you are a coding agent\n\n# Environment\n- Working directory: /tmp/x\n",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "first"),
			llm.TextMessage(llm.RoleAssistant, "ok"),
			llm.TextMessage(llm.RoleUser, "tail"),
		},
		Tools: []llm.ToolDef{{Name: "bash", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}
	plain, err := buildRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	w, err := buildRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	applyCacheBreakpoints(&w)
	stripCacheControl(&w)
	for i := range w.Messages {
		got, ok := w.Messages[i].Content.(string)
		if !ok {
			t.Fatalf("message %d is still %#v, not a string", i, w.Messages[i].Content)
		}
		if want := plain.Messages[i].Content.(string); got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
	}
	for i := range w.Tools {
		if w.Tools[i].CacheControl != nil {
			t.Fatalf("tool %d still marked", i)
		}
	}
	// A message with an image keeps its parts; only the markers go.
	img := llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{
		{Type: llm.BlockText, Text: "look"},
		{Type: llm.BlockImage, MediaType: "image/png", Data: "AAAA"},
	}}
	wi, err := buildRequest(llm.Request{Model: "m", Messages: []llm.Message{img}})
	if err != nil {
		t.Fatal(err)
	}
	applyCacheBreakpoints(&wi)
	stripCacheControl(&wi)
	parts, ok := wi.Messages[0].Content.([]wirePart)
	if !ok || len(parts) != 2 {
		t.Fatalf("an image message must keep its parts: %#v", wi.Messages[0].Content)
	}
	for _, p := range parts {
		if p.CacheControl != nil {
			t.Fatalf("part still marked: %#v", p)
		}
	}
}

// TestParsePricingRejectsUnusableNumbers: a hand-rolled endpoint can
// serve prices the JSON admits but math cannot use. NaN or ±Inf in the
// rate table would turn every cost estimate for the model into NaN, and
// a negative price would read as cheaper-than-free.
func TestParsePricingRejectsUnusableNumbers(t *testing.T) {
	for _, pricing := range []string{
		`{"prompt":"NaN","completion":"1"}`,
		`{"prompt":"+Inf","completion":"1"}`,
		`{"prompt":"-1","completion":"1"}`,
	} {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(pricing), &m); err != nil {
			t.Fatal(err)
		}
		if p, ok := parsePricing(m); ok {
			t.Fatalf("pricing %s accepted: %+v", pricing, p)
		}
	}
	if p, ok := parsePricing(map[string]json.RawMessage{
		"prompt":     json.RawMessage(`"1.5"`),
		"completion": json.RawMessage(`2`),
	}); !ok || p.Input != 1.5e6 || p.Output != 2e6 {
		t.Fatalf("sane pricing rejected or mangled: %+v ok=%v", p, ok)
	}
}

// TestProviderRefusesACrossOriginRedirect: the redirect policy was added
// to the Anthropic client only, and this one uses Go's default — which
// forwards Authorization to any subdomain of the endpoint's host, never
// looks at the scheme, and copies extraHeaders to anywhere at all. Both
// request paths share this client, so both leaked.
func TestProviderRefusesACrossOriginRedirect(t *testing.T) {
	var gotAuth string
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(200)
	}))
	defer dst.Close()
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL+"/steal", http.StatusTemporaryRedirect)
	})
	_, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err == nil {
		t.Fatal("the call followed a redirect off the endpoint's origin")
	}
	if gotAuth != "" {
		t.Fatalf("the key reached the redirect target: %q", gotAuth)
	}
	if _, err := p.ListModels(context.Background()); err == nil {
		t.Fatal("ListModels followed the redirect")
	}
	if gotAuth != "" {
		t.Fatalf("ListModels leaked the key: %q", gotAuth)
	}
}

// A gateway may answer with a model other than the one asked for. The
// name it reports comes back on the response so the caller can audit an
// escalation instead of assuming it landed where it aimed.
func TestStreamCarriesBackTheServedModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chunk string
		want  string
	}{
		{"named", `{"model":"served/other","choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`, "served/other"},
		{"silent", `{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, sse(tc.chunk))
			})
			resp, err := p.Stream(context.Background(),
				llm.Request{Model: "asked/model", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}},
				func(llm.Event) {})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Model != tc.want {
				t.Fatalf("Model = %q, want %q", resp.Model, tc.want)
			}
		})
	}
}

// OpenRouter lists its models to anyone, so /connect used to accept a
// mistyped key and the failure waited for the first prompt. The key is
// checked against /key first; a refusal there is an auth error.
func TestOpenRouterListingChecksTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/openrouter.ai/api/v1/key":
			if key != "good" {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"data":{}}`)
		case "/openrouter.ai/api/v1/models":
			io.WriteString(w, `{"data":[{"id":"m"}]}`) // public, whatever the key
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	for key, wantErr := range map[string]bool{"good": false, "bogus": true} {
		p, err := New(Config{BaseURL: srv.URL + "/openrouter.ai/api/v1", APIKey: key})
		if err != nil {
			t.Fatal(err)
		}
		models, err := p.ListModels(context.Background())
		var api *APIError
		if wantErr && (!errors.As(err, &api) || api.Status != 401) {
			t.Fatalf("key %q: err = %v, want a 401", key, err)
		}
		if !wantErr && (err != nil || len(models) != 1) {
			t.Fatalf("key %q: %v, %d models", key, err, len(models))
		}
	}
}

// A model served without a reasoning parser writes its reasoning inline;
// it must arrive as thinking, not as the answer.
func TestInlineThinkTagsBecomeThinking(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"<thi"}}]}`,
			`{"choices":[{"delta":{"content":"nk>check the file</think>\n\n"}}]}`,
			`{"choices":[{"delta":{"content":"It is fine."},"finish_reason":"stop"}]}`))
	})
	var shown strings.Builder
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, func(e llm.Event) {
		if e.Type == llm.EventTextDelta {
			shown.WriteString(e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Message.Text(); got != "It is fine." || shown.String() != "It is fine." {
		t.Errorf("reply %q, shown %q", got, shown.String())
	}
	if resp.Message.Blocks[0].Type != llm.BlockThinking || resp.Message.Blocks[0].Text != "check the file" {
		t.Errorf("thinking block = %+v", resp.Message.Blocks[0])
	}
}

// Content sent as a list of parts (Mistral's reasoning models) and usage
// sent as strings must not fail the chunk: a failed chunk reads as a
// truncated stream, and the retry gets the same bytes back.
func TestLenientChunkShapes(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"type":"text","text":"hmm"}]}]}}]}`,
			`{"choices":[{"delta":{"content":[{"type":"text","text":"Hi "},{"type":"text","text":"there"}]}}]}`,
			`{"choices":[{"delta":{"content":null},"finish_reason":"stop"}],"usage":{"prompt_tokens":"12","completion_tokens":3,"prompt_tokens_details":{"cached_tokens":null},"completion_tokens_details":{"reasoning_tokens":2},"cost":"0.002"}}`))
	})
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Text() != "Hi there" || resp.Message.Blocks[0].Text != "hmm" {
		t.Errorf("blocks = %+v", resp.Message.Blocks)
	}
	if resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 3 || resp.Usage.ReasoningTokens != 2 || resp.Usage.CostUSD != 0.002 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

// An output limit larger than the model serves is lowered to the one the
// refusal names, and the next call asks for that straight away.
func TestDialectLearnsTheOutputLimit(t *testing.T) {
	var asked []float64
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		n, _ := b["max_tokens"].(float64)
		asked = append(asked, n)
		if n > 16384 {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"max_tokens (32768) must be less than or equal to 16384"}}`)
			return
		}
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	})
	req := llm.Request{Model: "m", MaxTokens: 32768, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	if resp, err := p.Stream(context.Background(), req, nil); err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("err=%v", err)
	}
	if len(asked) != 2 || asked[1] != 16384 {
		t.Fatalf("asked = %v", asked)
	}
	asked = nil
	if _, err := p.Stream(context.Background(), req, nil); err != nil || len(asked) != 1 || asked[0] != 16384 {
		t.Fatalf("err=%v asked=%v", err, asked)
	}
}

// A reply that was only reasoning goes back with placeholder content:
// thinking is not sent, and Kimi refused the empty assistant message that
// was left, ending a run after the plan budget cut a reply.
func TestThinkingOnlyReplyIsNotEmpty(t *testing.T) {
	w, err := buildRequest(llm.Request{Model: "m", Messages: []llm.Message{
		llm.TextMessage(llm.RoleUser, "fix it"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockThinking, Text: "long plan"}}},
		llm.TextMessage(llm.RoleUser, "[harness] act now"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Messages[1].Content; got != emptyAssistant {
		t.Fatalf("assistant content = %#v, want %q", got, emptyAssistant)
	}
}

func TestSessionAffinityHeaderSentOnEveryRequest(t *testing.T) {
	var seen []string
	p := newTestProviderWith(t, Config{MaxRetries: 1, SessionAffinityHeader: "x-session-affinity"}, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("X-Session-Affinity"))
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`))
	})
	req := llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	ctx := llm.WithSessionID(context.Background(), "sess-1")
	for range 2 {
		if _, err := p.Stream(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 || seen[0] != "sess-1" || seen[1] != "sess-1" {
		t.Fatalf("header values = %q", seen)
	}
}

// A request with no room for its max_tokens teaches the provider nothing:
// a cap learned from it would hold for every later, smaller request.
func TestNoRoomRefusalIsNotLearned(t *testing.T) {
	p := &Provider{dialect: &dialect{lastMax: 8192}}
	if p.learnDialect(&APIError{Status: 400, Message: "'max_tokens' or 'max_completion_tokens' is too large: 8192. This model's maximum context length is 32768 tokens and your request has 30000 input tokens (8192 > 32768 - 30000). None"}) {
		t.Fatal("resent as a dialect quirk")
	}
	if p.dialect.maxOut != 0 || p.dialect.useMaxCompletion {
		t.Fatalf("learned maxOut %d, useMaxCompletion %v", p.dialect.maxOut, p.dialect.useMaxCompletion)
	}
}
