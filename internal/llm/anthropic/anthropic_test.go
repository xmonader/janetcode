package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func event(name, data string) string {
	return "event: " + name + "\ndata: " + data + "\n\n"
}

func newTestProvider(t *testing.T, handler http.HandlerFunc) *Provider {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p, err := New(Config{APIKey: "k", BaseURL: srv.URL, Thinking: true, Effort: "high", MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{}); err != llm.ErrNoAPIKey {
		t.Fatalf("err = %v", err)
	}
	if _, err := New(Config{APIKey: "k", Effort: "ultra"}); err == nil {
		t.Fatal("expected invalid effort error")
	}
}

// A gateway that speaks the Messages API but wants Authorization: Bearer
// (the Hero AI broker refuses x-api-key with 401). Bearer sends only that
// header, and an ANTHROPIC_API_KEY in the environment adds no second one.
func TestBearerAuthSendsOnlyTheBearerHeader(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "from-env")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	}))
	t.Cleanup(srv.Close)
	for _, bearer := range []bool{true, false} {
		p, err := New(Config{APIKey: "tok", BaseURL: srv.URL, Bearer: bearer})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Stream(context.Background(), llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil); err != nil {
			t.Fatal(err)
		}
		if bearer && (got.Get("Authorization") != "Bearer tok" || got.Get("X-Api-Key") != "") {
			t.Fatalf("bearer: headers = %v", got)
		}
		if !bearer && (got.Get("X-Api-Key") != "tok" || got.Get("Authorization") != "") {
			t.Fatalf("api key: headers = %v", got)
		}
	}
}

func TestStreamMapsRequestAndResponse(t *testing.T) {
	var body map[string]any
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "k" {
			t.Errorf("missing api key header")
		}
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":20,"output_tokens":1,"cache_read_input_tokens":8,"cache_creation_input_tokens":2}}}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig123"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":0}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":1}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"a.go\"}"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":2}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":15}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	})
	req := llm.Request{
		Model:  "claude-opus-5",
		System: "You are a coding agent.",
		Messages: []llm.Message{
			llm.TextMessage(llm.RoleUser, "hi"),
			{Role: llm.RoleAssistant, Blocks: []llm.Block{
				{Type: llm.BlockThinking, Text: "t", Signature: "s"},
				{Type: llm.BlockThinking, Text: "unsigned from another provider"},
				{Type: llm.BlockText, Text: "ok"},
				{Type: llm.BlockToolUse, ID: "c0", Name: "bash", Input: json.RawMessage(`{"command":"pwd"}`)},
			}},
			llm.ToolResultMessage(llm.ToolResult("c0", "", true)),
		},
		Tools:     []llm.ToolDef{{Name: "bash", Description: "d", InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`)}},
		MaxTokens: 100,
	}
	var events []llm.Event
	resp, err := p.Stream(context.Background(), req, func(e llm.Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	// Request body checks.
	if body["model"] != "claude-opus-5" || body["max_tokens"].(float64) != 100 {
		t.Errorf("model/max_tokens wrong: %v", body)
	}
	sys := body["system"].([]any)[0].(map[string]any)
	if sys["text"] != "You are a coding agent." || sys["cache_control"] == nil {
		t.Errorf("system = %v", sys)
	}
	if th := body["thinking"].(map[string]any); th["type"] != "adaptive" || th["display"] != "summarized" {
		t.Errorf("thinking = %v", th)
	}
	if oc := body["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Errorf("output_config = %v", oc)
	}
	tools := body["tools"].([]any)
	schema := tools[0].(map[string]any)["input_schema"].(map[string]any)
	if schema["type"] != "object" || schema["additionalProperties"] != false || schema["required"].([]any)[0] != "command" {
		t.Errorf("schema = %v", schema)
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %v", msgs)
	}
	asst := msgs[1].(map[string]any)["content"].([]any)
	if len(asst) != 3 {
		t.Fatalf("assistant content = %v (unsigned thinking should be dropped)", asst)
	}
	if asst[0].(map[string]any)["type"] != "thinking" || asst[0].(map[string]any)["signature"] != "s" {
		t.Errorf("thinking block = %v", asst[0])
	}
	if tu := asst[2].(map[string]any); tu["type"] != "tool_use" || tu["input"].(map[string]any)["command"] != "pwd" {
		t.Errorf("tool_use = %v", tu)
	}
	tr := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if tr["type"] != "tool_result" || tr["is_error"] != true || tr["tool_use_id"] != "c0" {
		t.Errorf("tool_result = %v", tr)
	}
	// Response checks.
	if resp.StopReason != llm.StopToolUse {
		t.Errorf("stop = %s", resp.StopReason)
	}
	if resp.Usage != (llm.Usage{InputTokens: 20, OutputTokens: 15, CacheReadTokens: 8, CacheWriteTokens: 2}) {
		t.Errorf("usage = %+v", resp.Usage)
	}
	b := resp.Message.Blocks
	if len(b) != 3 {
		t.Fatalf("blocks = %+v", b)
	}
	if b[0].Type != llm.BlockThinking || b[0].Text != "plan" || b[0].Signature != "sig123" {
		t.Errorf("thinking = %+v", b[0])
	}
	if b[1].Type != llm.BlockText || b[1].Text != "Hello" {
		t.Errorf("text = %+v", b[1])
	}
	if b[2].Type != llm.BlockToolUse || b[2].ID != "toolu_1" || b[2].Name != "read_file" || string(b[2].Input) != `{"path":"a.go"}` {
		t.Errorf("tool = %+v %s", b[2], b[2].Input)
	}
	var text, thinking, partial string
	var start, end *llm.Block
	for _, e := range events {
		switch e.Type {
		case llm.EventTextDelta:
			text += e.Text
		case llm.EventThinkingDelta:
			thinking += e.Text
		case llm.EventToolUseDelta:
			partial += e.Text
		case llm.EventToolUseStart:
			start = e.Block
		case llm.EventToolUseEnd:
			end = e.Block
		}
	}
	if text != "Hello" || thinking != "plan" || partial != `{"path":"a.go"}` {
		t.Errorf("deltas: text=%q thinking=%q partial=%q", text, thinking, partial)
	}
	if start == nil || start.Name != "read_file" || end == nil || string(end.Input) != `{"path":"a.go"}` {
		t.Errorf("tool events: start=%+v end=%+v", start, end)
	}
}

func TestStreamAPIError(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Request-Id", "req-1")
		w.WriteHeader(401)
		io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key sk-ant-echoed"}}`)
	})
	_, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	ae, ok := err.(*APIError)
	// A proxy can echo the request's API key into a 401 body, so the body
	// is dropped and only the status speaks; the request id still survives.
	if !ok || ae.Status != 401 || ae.Message != "Unauthorized (request req-1)" || strings.Contains(err.Error(), "sk-ant-echoed") {
		t.Fatalf("err = %v", err)
	}

	// A structured message on a non-auth status is kept but capped, so a
	// debug-page flood cannot reach the transcript.
	p = newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"`+strings.Repeat("boom ", 200)+`"}}`)
	})
	_, err = p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	ae, ok = err.(*APIError)
	if !ok || ae.Status != 500 {
		t.Fatalf("err = %v", err)
	}
	if runes := len([]rune(ae.Message)); runes > 301 {
		t.Fatalf("message not capped: %d runes", runes)
	}
}

func TestStreamRefusalAndEndTurn(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"no"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":0}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"refusal","stop_sequence":null,"stop_details":{"type":"refusal","category":"cyber"}},"usage":{"output_tokens":2}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	})
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != llm.StopRefusal || resp.Message.Text() != "no" {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestEmptyAssistantMessageIsReplayable(t *testing.T) {
	params, err := buildParams(llm.Request{Model: "m", Messages: []llm.Message{
		llm.TextMessage(llm.RoleUser, "hi"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: ""}}},
		llm.TextMessage(llm.RoleUser, "again"),
	}}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(params.Messages[1])
	if !strings.Contains(string(raw), "(empty response)") {
		t.Fatalf("assistant message = %s", raw)
	}
	if _, err := buildParams(llm.Request{Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText}}}}}, Config{}); err == nil {
		t.Fatal("empty user message should be rejected")
	}
}

func TestBuildParamsImages(t *testing.T) {
	params, err := buildParams(llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "what is this"},
			{Type: llm.BlockImage, MediaType: "image/png", Data: "AAAA"},
		}},
	}}, Config{APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(params.Messages)
	for _, want := range []string{`"type":"image"`, `"media_type":"image/png"`, `"data":"AAAA"`, `"type":"base64"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %s in %s", want, raw)
		}
	}
}

func TestKeyRotationAndListModels(t *testing.T) {
	var keysSeen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"claude-a","display_name":"Claude A","type":"model","created_at":"2025-01-01T00:00:00Z"}],"has_more":false,"first_id":"claude-a","last_id":"claude-a"}`)
			return
		}
		keysSeen = append(keysSeen, key)
		if key == "k1" {
			w.WriteHeader(429)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":0}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	}))
	defer srv.Close()
	p, err := New(Config{APIKey: "k1", APIKeys: []string{"k2"}, BaseURL: srv.URL, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	if p.Keys() != 2 {
		t.Fatalf("keys = %d", p.Keys())
	}
	resp, err := p.Stream(context.Background(), llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, nil)
	if err != nil || resp.Message.Text() != "ok" {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	if len(keysSeen) < 2 || keysSeen[0] != "k1" || keysSeen[len(keysSeen)-1] != "k2" {
		t.Fatalf("keys tried = %v", keysSeen)
	}
	models, err := p.ListModels(context.Background())
	if err != nil || len(models) != 1 || models[0].ID != "claude-a" || models[0].Name != "Claude A" {
		t.Fatalf("models = %+v err = %v", models, err)
	}
}

// The system prompt is cached in two pieces. Everything above the
// environment heading is the same for every session on this build, so it
// keeps its own cache entry and survives a `cd`, a subagent that appends
// its brief, or an eval task run in another directory — each of which
// rewrites only the tail.
func TestSystemPromptIsCachedAboveTheEnvironment(t *testing.T) {
	const static = "You are janetcode.\n\n"
	const env = "# Environment\n- Working directory: /tmp/one\n"
	blocks := systemBlocks(static+env, "")
	if len(blocks) != 2 {
		t.Fatalf("got %d blocks, want the prompt split at the heading: %+v", len(blocks), blocks)
	}
	if blocks[0].Text != static || blocks[1].Text != env {
		t.Fatalf("split at the wrong place: %q | %q", blocks[0].Text, blocks[1].Text)
	}
	for i, b := range blocks {
		if b.CacheControl.Type == "" {
			t.Errorf("block %d carries no cache_control", i)
		}
	}
	// The static half does not move when the working directory does.
	other := systemBlocks(static+"# Environment\n- Working directory: /tmp/two\n", "")
	if other[0].Text != blocks[0].Text {
		t.Fatal("the cached prefix changed with the working directory")
	}
	// A prompt with no environment section is still one cached block.
	if one := systemBlocks("no heading here", ""); len(one) != 1 || one[0].CacheControl.Type == "" {
		t.Fatalf("unsectioned prompt = %+v", one)
	}
}

// A tool call the provider sent without a name or an id cannot be run,
// and once in the history it makes every later turn invalid.
func TestToolCallWithoutNameOrIDIsRejected(t *testing.T) {
	for _, tc := range []struct{ name, block, want string }{
		{"no name", `{"type":"tool_use","id":"toolu_1","name":"","input":{}}`, "has no name"},
		{"no id", `{"type":"tool_use","id":"","name":"read_file","input":{}}`, "has no id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
				io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":`+tc.block+`}`))
				io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":0}`))
				io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":1}}`))
				io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
			})
			req := llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
			_, err := p.Stream(context.Background(), req, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// Some Anthropic-compatible endpoints answer with tool calls and
// stop_reason "end_turn". The agent ends a turn on end_turn and answers any
// tool calls in it as not run, so those calls were dropped; the OpenAI path
// already treats a reply that called tools as stopping for them.
func TestToolCallsUnderEndTurnStopForTools(t *testing.T) {
	p := newTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`))
		io.WriteString(w, event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`))
		io.WriteString(w, event("content_block_stop", `{"type":"content_block_stop","index":0}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	})
	req := llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	resp, err := p.Stream(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != llm.StopToolUse {
		t.Fatalf("stop = %v, want tool use", resp.StopReason)
	}
}

func TestSessionAffinityHeaderSent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("X-Session-Affinity"))
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{APIKey: "k", BaseURL: srv.URL, SessionAffinityHeader: "x-session-affinity"})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "m", MaxTokens: 10, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	for _, id := range []string{"s1", "s1", "s2"} {
		if _, err := p.Stream(llm.WithSessionID(context.Background(), id), req, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 3 || got[0] != "s1" || got[1] != "s1" || got[2] != "s2" {
		t.Fatalf("header values = %q", got)
	}
}

// WarmCache sends the same prefix as a real request, with the output cap
// cut down, and reports what the call used.
func TestWarmCacheKeepsPrefixAndCapsOutput(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		if b["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
			io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
			io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"m2","type":"message","role":"assistant","model":"x","content":[],"stop_reason":"max_tokens","usage":{"input_tokens":3,"output_tokens":1,"cache_read_input_tokens":900}}`)
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{APIKey: "k", BaseURL: srv.URL, Thinking: true, Effort: "high", MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "m", System: "sys", MaxTokens: 4096, Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")},
		Tools: []llm.ToolDef{{Name: "t", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
	if _, err := p.Stream(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	u, err := p.WarmCache(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if u.CacheReadTokens != 900 || u.InputTokens != 3 {
		t.Fatalf("usage = %+v", u)
	}
	if len(bodies) != 2 {
		t.Fatalf("requests = %d", len(bodies))
	}
	real, warm := bodies[0], bodies[1]
	if warm["max_tokens"].(float64) > 16 {
		t.Fatalf("warm max_tokens = %v", warm["max_tokens"])
	}
	for _, k := range []string{"system", "tools", "messages", "thinking", "output_config", "cache_control", "model"} {
		a, _ := json.Marshal(real[k])
		b, _ := json.Marshal(warm[k])
		if string(a) != string(b) {
			t.Errorf("%s differs: %s vs %s", k, a, b)
		}
	}
}

func TestCacheTTLOnEveryBreakpoint(t *testing.T) {
	req := llm.Request{Model: "m", MaxTokens: 10, System: "static\n# Environment\ncwd",
		Messages: []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: "hi"}}}}}
	body := func(ttl string) string {
		p, err := buildParams(req, Config{APIKey: "k", CacheTTL: ttl})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(p)
		return string(b)
	}
	one := body("1h")
	if n, c := strings.Count(one, `"cache_control"`), strings.Count(one, `"ttl":"1h"`); n != 3 || c != n {
		t.Fatalf("want 3 breakpoints all with ttl 1h, got %d/%d: %s", c, n, one)
	}
	for _, ttl := range []string{"", "5m"} {
		if b := body(ttl); strings.Contains(b, `"ttl"`) || !strings.Contains(b, `"cache_control":{"type":"ephemeral"}`) {
			t.Fatalf("ttl %q must send no ttl field: %s", ttl, b)
		}
	}
	if body("") != body("5m") {
		t.Fatal("default and 5m differ")
	}
}

// A model that refuses adaptive thinking is asked again without it, and
// not asked with it a second time.
func TestModelWithoutAdaptiveThinkingIsRetriedWithoutIt(t *testing.T) {
	var thought []bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		json.Unmarshal(raw, &b)
		_, has := b["thinking"]
		thought = append(thought, has)
		if has {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"adaptive thinking is not supported on this model"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, event("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"x","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`))
		io.WriteString(w, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
		io.WriteString(w, event("message_stop", `{"type":"message_stop"}`))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{APIKey: "k", BaseURL: srv.URL, Thinking: true, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	req := llm.Request{Model: "claude-sonnet-4-5", Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}
	for range 2 {
		if _, err := p.Stream(context.Background(), req, nil); err != nil {
			t.Fatal(err)
		}
	}
	if want := []bool{true, false, false}; !slices.Equal(thought, want) {
		t.Fatalf("thinking sent per request = %v, want %v", thought, want)
	}
}
