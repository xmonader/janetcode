package webui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/llm/anthropic"
	"github.com/xmonader/janetcode/internal/llm/openai"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

type webLimit struct {
	s *server
	// offset moves the server's clock ahead of the real one.
	offset atomic.Int64
	mu     sync.Mutex
	bodies []string
}

// newWebLimit is a server on a real provider of the given kind whose first
// request is refused with a window that resets in four hours.
func newWebLimit(t *testing.T, kind string) *webLimit {
	t.Helper()
	w := &webLimit{}
	ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.bodies = append(w.bodies, string(body))
		n := len(w.bodies)
		w.mu.Unlock()
		if n == 1 {
			rw.Header().Set("Retry-After", "14400")
			rw.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(rw, `{"type":"error","error":{"type":"rate_limit_error","message":"Weekly usage limit reached"}}`)
			return
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		if kind == "openai" {
			io.WriteString(rw, `data: {"choices":[{"index":0,"delta":{"content":"all finished"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		for _, e := range [][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"all finished"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`},
			{"message_stop", `{"type":"message_stop"}`},
		} {
			io.WriteString(rw, "event: "+e[0]+"\ndata: "+e[1]+"\n\n")
		}
	}))
	t.Cleanup(ts.Close)
	var prov llm.Provider
	var err error
	if kind == "anthropic" {
		prov, err = anthropic.New(anthropic.Config{APIKey: "k", BaseURL: ts.URL, MaxRetries: -1})
	} else {
		prov, err = openai.New(openai.Config{APIKey: "k", BaseURL: ts.URL, MaxRetries: -1})
	}
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{Provider: prov, Tools: tool.NewRegistry(), Model: "m", Log: sess, Root: root}
	ctx, stop := context.WithCancel(context.Background())
	w.s = newServer(ctx, Options{Agent: ag, Session: sess, Provider: "fake", Cwd: root})
	w.s.limit.wait.Now = func() time.Time { return time.Now().Add(time.Duration(w.offset.Load())) }
	w.s.limit.wait.Jitter = func() time.Duration { return 10 * time.Second }
	t.Cleanup(func() {
		stop()
		waitFor(t, w.idle)
	})
	if err := w.s.submit("hello"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return w.waiting() })
	return w
}

func (w *webLimit) waiting() bool {
	w.s.limit.mu.Lock()
	defer w.s.limit.mu.Unlock()
	return w.s.limit.wait.Pending()
}

func (w *webLimit) idle() bool {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	return !w.s.running
}

func (w *webLimit) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.bodies...)
}

func (w *webLimit) thread() string {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	var b strings.Builder
	for _, e := range w.s.entries {
		b.WriteString(e.Text + "\n")
	}
	return b.String()
}

func (w *webLimit) status() string {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	return w.s.status
}

func TestWebTurnContinuesWhenTheLimitResets(t *testing.T) {
	for _, kind := range []string{"anthropic", "openai"} {
		t.Run(kind, func(t *testing.T) {
			w := newWebLimit(t, kind)
			waitFor(t, func() bool { return strings.Contains(w.status(), "continues at ") })
			for _, want := range []string{"weekly usage limit reached for fake", "resets at ", "Esc in the message box or a new message cancels"} {
				if v := w.thread(); !strings.Contains(v, want) {
					t.Fatalf("no %q:\n%s", want, v)
				}
			}
			w.s.limitTick()
			if len(w.requests()) != 1 {
				t.Fatal("continued before the reset")
			}
			w.offset.Store(int64(9 * time.Hour))
			w.s.limitTick()
			waitFor(t, func() bool { return w.idle() && strings.Contains(w.thread(), "all finished") })
			reqs := w.requests()
			if len(reqs) != 2 || reqs[1] != reqs[0] {
				t.Fatalf("not the refused request again: %q", reqs)
			}
			if w.waiting() {
				t.Fatal("still waiting")
			}
		})
	}
}

func TestWebLimitWaitIsCalledOff(t *testing.T) {
	for name, leave := range map[string]func(t *testing.T, w *webLimit){
		"esc": func(t *testing.T, w *webLimit) {
			w.s.doCancel(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/cancel", nil))
		},
		"prompt": func(t *testing.T, w *webLimit) {
			if err := w.s.submit("something else"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, w.idle)
		},
		"clear": func(t *testing.T, w *webLimit) {
			if err := w.s.runCommand("/clear"); err != nil {
				t.Fatal(err)
			}
		},
		"model": func(_ *testing.T, w *webLimit) {
			w.s.opts.Agent.UpdateSettings(func(st *agent.Settings) { st.Model = "other" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWebLimit(t, "openai")
			leave(t, w)
			sent := len(w.requests())
			w.offset.Store(int64(10 * time.Hour))
			w.s.limitTick()
			waitFor(t, w.idle)
			if w.waiting() || len(w.requests()) != sent {
				t.Fatalf("still continued:\n%s", w.thread())
			}
			if strings.Contains(w.status(), "continues at ") {
				t.Fatalf("countdown left behind: %q", w.status())
			}
		})
	}
}
