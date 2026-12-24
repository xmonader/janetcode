package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// vendorServer is a provider whose base URL is base, talking to a local
// server that keeps every body and refuses the first refusals with status
// and message.
func vendorServer(t *testing.T, cfg Config, refusals, status int, message string) (*Provider, *[]string) {
	t.Helper()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if len(bodies) <= refusals {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	cfg.APIKey, cfg.MaxRetries = "k", -1
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p.http = &http.Client{Transport: rewriteTransport{u}}
	return p, &bodies
}

func ask(t *testing.T, p *Provider, req llm.Request) {
	t.Helper()
	req.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}
	if _, err := p.Stream(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
}

// vendorFields is the reasoning controls a body carries.
func vendorFields(t *testing.T, body string) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range []string{"thinking", "reasoning_effort", "reasoning"} {
		if v, ok := m[k]; ok {
			out = append(out, k+"="+string(v))
		}
	}
	return strings.Join(out, " ")
}

const (
	deepSeekBase = "https://api.deepseek.com/v1"
	zaiBase      = "https://api.z.ai/api/coding/paas/v4"
	bigModelBase = "https://open.bigmodel.cn/api/paas/v4"
	kimiBase     = "https://api.kimi.com/coding/v1"
	moonshotBase = "https://api.moonshot.ai/v1"
)

func TestVendorReasoningFields(t *testing.T) {
	const off = `thinking={"type":"disabled"}`
	eff := func(v string) string { return `reasoning_effort="` + v + `"` }
	cases := []struct {
		base, model, effort string
		noThinking          bool
		want                string
	}{
		{deepSeekBase, "deepseek-v4-pro", "", false, ""},
		{deepSeekBase, "deepseek-v4-pro", "low", false, eff("low")},
		{deepSeekBase, "deepseek-v4-pro", "medium", false, eff("high")},
		{deepSeekBase, "deepseek-v4-pro", "xhigh", false, eff("high")},
		{deepSeekBase, "deepseek-v4-pro", "max", false, eff("max")},
		{deepSeekBase, "deepseek-v4-pro", "low", true, off},

		{zaiBase, "glm-4.7", "high", false, ""},
		{zaiBase, "glm-4.7", "low", true, off},
		{zaiBase, "glm-5.2", "low", false, eff("high")},
		{zaiBase, "glm-5.2", "xhigh", false, eff("max")},
		{zaiBase, "glm-5.3-flash", "medium", false, eff("medium")},
		{zaiBase, "glm-5.3", "max", true, eff("low")},
		{zaiBase, "glm-5.4", "xhigh", false, eff("max")},
		{zaiBase, "glm-5.4", "", true, off},
		{bigModelBase, "glm-5", "", true, off},
		{zaiBase, "glm-4", "high", true, ""},
		{zaiBase, "something-else", "high", true, ""},

		{kimiBase, "kimi-for-coding", "", false, ""},
		{kimiBase, "kimi-for-coding", "medium", false, eff("high")},
		{kimiBase, "k3", "low", false, eff("low")},
		{kimiBase, "kimi-for-coding-highspeed", "low", false, ""},
		{kimiBase, "kimi-for-coding", "low", true, off},
		{moonshotBase, "kimi-k3", "max", false, eff("max")},
		{moonshotBase, "kimi-k2.6", "max", false, ""},

		// Nothing goes to a host that is not the vendor's own.
		{"https://api.openai.com/v1", "glm-5.3", "low", true, ""},
		{"https://opencode.ai/zen/v1", "deepseek-v4-pro", "low", true, ""},
		{"https://api.deepseek.com.example.org/v1", "deepseek-v4-pro", "low", true, ""},
		{"https://openrouter.ai/api/v1", "z-ai/glm-5.3", "low", true, `reasoning={"effort":"low"}`},
	}
	for _, c := range cases {
		p, bodies := vendorServer(t, Config{BaseURL: c.base}, 0, 0, "")
		ask(t, p, llm.Request{Model: c.model, Effort: c.effort, NoThinking: c.noThinking})
		if got := vendorFields(t, (*bodies)[0]); got != c.want {
			t.Errorf("%s %s effort=%q noThinking=%v: %q, want %q", c.base, c.model, c.effort, c.noThinking, got, c.want)
		}
	}
}

// "thinking": false turns it off on every call, not only side calls.
func TestDisableThinking(t *testing.T) {
	for _, c := range []struct{ base, model, want string }{
		{deepSeekBase, "deepseek-v4-pro", `thinking={"type":"disabled"}`},
		{zaiBase, "glm-5.3", `reasoning_effort="low"`},
		{"https://api.openai.com/v1", "gpt", ""},
	} {
		p, bodies := vendorServer(t, Config{BaseURL: c.base, DisableThinking: true}, 0, 0, "")
		ask(t, p, llm.Request{Model: c.model, Effort: "max"})
		if got := vendorFields(t, (*bodies)[0]); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.base, c.model, got, c.want)
		}
		if llm.HonoursEffort(p, c.model) {
			t.Errorf("%s %s claims a tier with thinking off", c.base, c.model)
		}
	}
}

// A host that refuses the field is asked once more without it, and the
// model is not sent it again; its siblings still are.
func TestRefusedReasoningFieldIsDropped(t *testing.T) {
	for _, c := range []struct {
		status int
		msg    string
	}{
		{400, "thinking.type disabled is not supported"},
		{422, "unknown variant for reasoning_effort"},
		{400, "Invalid API parameter, please check the documentation."},
		{400, "API 调用参数有误，请检查文档。"},
	} {
		p, bodies := vendorServer(t, Config{BaseURL: zaiBase}, 1, c.status, c.msg)
		ask(t, p, llm.Request{Model: "glm-5.4", NoThinking: true})
		ask(t, p, llm.Request{Model: "glm-5.4", NoThinking: true})
		ask(t, p, llm.Request{Model: "glm-4.7", NoThinking: true})
		if len(*bodies) != 4 {
			t.Fatalf("%q: %d requests", c.msg, len(*bodies))
		}
		for i, want := range []string{`thinking={"type":"disabled"}`, "", "", `thinking={"type":"disabled"}`} {
			if got := vendorFields(t, (*bodies)[i]); got != want {
				t.Errorf("%q request %d: %q, want %q", c.msg, i, got, want)
			}
		}
		if llm.HonoursEffort(p, "glm-5.4") || !llm.HonoursEffort(p, "glm-5.3") {
			t.Errorf("%q: EffortSupport does not follow the refusal", c.msg)
		}
	}
}

// DeepSeek's demand for replayed reasoning names thinking too; it is the
// replay that answers it, not dropping the fields.
func TestReplayDemandKeepsReasoningFields(t *testing.T) {
	p, bodies := vendorServer(t, Config{BaseURL: deepSeekBase}, 1, 400,
		"The `reasoning_content` in the thinking mode must be passed back to the API.")
	ask(t, p, llm.Request{Model: "deepseek-v4-pro", Effort: "max", DropReasoning: true})
	if got := vendorFields(t, (*bodies)[1]); got != `reasoning_effort="max"` || !p.mustReplay() {
		t.Errorf("resent %q, replay %v", got, p.mustReplay())
	}
}

// A vendor with only on and off must not claim tiers, and a short ladder
// says what it sends.
func TestEffortSupportPerModel(t *testing.T) {
	for _, c := range []struct {
		base, model string
		sent        bool
		note        string
	}{
		{deepSeekBase, "deepseek-v4-pro", true, "medium as high"},
		{zaiBase, "glm-4.7", false, "on or off only"},
		{zaiBase, "glm-5.2", true, "low as high"},
		{zaiBase, "glm-5.3", true, "xhigh as max"},
		{kimiBase, "k3", true, "has low, high, max"},
		{moonshotBase, "kimi-k2.6", false, "on or off only"},
		{"https://openrouter.ai/api/v1", "m", true, ""},
		{"https://api.openai.com/v1", "m", false, ""},
	} {
		p, err := New(Config{BaseURL: c.base, APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		sent, note := p.EffortSupport(c.model)
		if sent != c.sent || !strings.Contains(note, c.note) || llm.HonoursEffort(p, c.model) != c.sent {
			t.Errorf("%s %s: %v %q, want %v %q", c.base, c.model, sent, note, c.sent, c.note)
		}
		if llm.EffortChangeKeepsCache(p) {
			t.Errorf("%s claims a tier change keeps the cache", c.base)
		}
	}
}

func TestVendorHosts(t *testing.T) {
	for base, want := range map[string]vendor{
		"https://api.deepseek.com":                    vendorDeepSeek,
		"https://api.z.ai/api/coding/paas/v4":         vendorGLM,
		"https://open.bigmodel.cn/api/paas/v4":        vendorGLM,
		"https://api.kimi.com/coding/v1":              vendorKimi,
		"https://api.kimi.ai/coding/v1":               vendorKimi,
		"https://api.moonshot.ai/v1":                  vendorKimi,
		"https://api.kimi.com.example.org/coding/v1":  vendorNone,
		"https://notz.ai/v1":                          vendorNone,
		"https://openrouter.ai/api/v1":                vendorNone,
		"http://127.0.0.1:8080/v1?x=api.deepseek.com": vendorNone,
	} {
		if got := vendorOf(base); got != want {
			t.Errorf("vendorOf(%q) = %d, want %d", base, got, want)
		}
	}
}
