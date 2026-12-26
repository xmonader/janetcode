package tui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/llm/anthropic"
	"github.com/xmonader/janetcode/internal/llm/openai"
	"github.com/xmonader/janetcode/internal/quota"
)

// planServer is a provider whose replies are scripted: "tool" asks for a
// write_file, "limit" refuses with a used-up window that resets in four
// hours, "done" answers.
type planServer struct {
	mu      sync.Mutex
	replies []string
	bodies  []string
}

func (s *planServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func (s *planServer) next(body string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, body)
	if len(s.replies) == 0 {
		return "done"
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r
}

func sse(w io.Writer, name, data string) {
	if name != "" {
		io.WriteString(w, "event: "+name+"\n")
	}
	io.WriteString(w, "data: "+data+"\n\n")
}

const writeArgs = `{\"path\":\"a.txt\",\"content\":\"hello\"}`

func anthropicReply(w http.ResponseWriter, kind string) {
	w.Header().Set("Content-Type", "text/event-stream")
	sse(w, "message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`)
	stop := "end_turn"
	if kind == "tool" {
		stop = "tool_use"
		sse(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c1","name":"write_file","input":{}}}`)
		sse(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"`+writeArgs+`"}}`)
	} else {
		sse(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		sse(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"all finished"}}`)
	}
	sse(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
	sse(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+stop+`","stop_sequence":null},"usage":{"output_tokens":1}}`)
	sse(w, "message_stop", `{"type":"message_stop"}`)
}

func openaiReply(w http.ResponseWriter, kind string) {
	w.Header().Set("Content-Type", "text/event-stream")
	if kind == "tool" {
		sse(w, "", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":"`+writeArgs+`"}}]}}]}`)
		sse(w, "", `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	} else {
		sse(w, "", `{"choices":[{"index":0,"delta":{"content":"all finished"}}]}`)
		sse(w, "", `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	}
	sse(w, "", "[DONE]")
}

type limitRig struct {
	*harness
	srv   *planServer
	clock time.Time
	root  string
}

// newLimitRig is a session on a real provider of the given kind against a
// fake server, with a clock the test moves.
func newLimitRig(t *testing.T, kind string, cfg *config.Config, replies ...string) *limitRig {
	t.Helper()
	ps := &planServer{replies: replies}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch reply := ps.next(string(body)); {
		case reply == "limit":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "14400")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"5-hour usage limit reached"}}`)
		case kind == "anthropic":
			anthropicReply(w, reply)
		default:
			openaiReply(w, reply)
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
	opts := fakeOptions(t)
	opts.Agent.Provider = prov
	opts.Agent.AutoEdits = true
	opts.Config = cfg
	rig := &limitRig{harness: newHarnessFor(t, opts), srv: ps, clock: time.Now(), root: opts.Cwd}
	rig.m.limit.wait.Now = func() time.Time { return rig.clock }
	rig.m.limit.wait.Jitter = func() time.Duration { return 10 * time.Second }
	return rig
}

func (r *limitRig) ask(text string) {
	r.t.Helper()
	r.keys(text)
	r.enter()
	r.pump(func() bool { return !r.m.turn.running })
}

// tick moves the clock by d and lets the session's tick see it.
func (r *limitRig) tick(d time.Duration) {
	r.clock = r.clock.Add(d)
	r.update(tickMsg(r.clock))
}

func (r *limitRig) view() string { return plain(r.m.View()) }

func TestTurnContinuesWhenTheLimitResets(t *testing.T) {
	for _, kind := range []string{"anthropic", "openai"} {
		t.Run(kind, func(t *testing.T) {
			r := newLimitRig(t, kind, nil, "tool", "limit", "done")
			r.ask("write it")
			for _, want := range []string{"5-hour usage limit reached for fake", "resets at ", "esc or a new message cancels", "continues at "} {
				if v := r.view(); !strings.Contains(v, want) {
					t.Fatalf("no %q:\n%s", want, v)
				}
			}
			written := filepath.Join(r.root, "a.txt")
			if err := os.WriteFile(written, []byte("edited since"), 0o644); err != nil {
				t.Fatal(err)
			}
			r.tick(3 * time.Hour)
			if r.m.turn.running || len(r.srv.requests()) != 2 {
				t.Fatal("continued before the reset")
			}
			// The server counts from the real clock, so a slow run is past the hour.
			if v := r.view(); !strings.Contains(v, "in 1h ") && !strings.Contains(v, "in 59m") {
				t.Fatalf("no countdown:\n%s", v)
			}
			// The machine sleeps well past the reset.
			r.tick(8 * time.Hour)
			r.pump(func() bool { return !r.m.turn.running && strings.Contains(r.view(), "all finished") })
			reqs := r.srv.requests()
			if len(reqs) != 3 || reqs[2] != reqs[1] {
				t.Fatalf("the refused request was not sent again as it was: %d requests\n%s\n%s", len(reqs), reqs[1], reqs[len(reqs)-1])
			}
			if got, _ := os.ReadFile(written); string(got) != "edited since" {
				t.Fatalf("the finished call ran again: %q", got)
			}
			r.tick(9 * time.Hour)
			if len(r.srv.requests()) != 3 || r.m.turn.running {
				t.Fatal("continued twice")
			}
		})
	}
}

func TestLimitWaitIsCalledOff(t *testing.T) {
	for name, leave := range map[string]func(r *limitRig){
		"esc":      func(r *limitRig) { r.update(tea.KeyMsg{Type: tea.KeyEsc}) },
		"prompt":   func(r *limitRig) { r.ask("something else") },
		"clear":    func(r *limitRig) { r.keys("/clear"); r.enter() },
		"model":    func(r *limitRig) { r.m.opts.Agent.UpdateSettings(func(s *agent.Settings) { s.Model = "other" }) },
		"provider": func(r *limitRig) { r.m.opts.Provider = "another" },
		"quit":     func(r *limitRig) { r.m.quit() },
		"off": func(r *limitRig) {
			off := false
			r.m.opts.Config = &config.Config{LimitResume: &off}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLimitRig(t, "openai", nil, "limit", "done")
			r.ask("hello")
			if !r.m.limit.wait.Pending() {
				t.Fatalf("not waiting:\n%s", r.view())
			}
			leave(r)
			sent := len(r.srv.requests())
			r.tick(10 * time.Hour)
			if r.m.limit.wait.Pending() || r.m.turn.running || len(r.srv.requests()) != sent {
				t.Fatalf("still continued:\n%s", r.view())
			}
		})
	}
}

// The same reset again is not waited for.
func TestLimitHitAgainWithoutALaterResetStops(t *testing.T) {
	r := newLimitRig(t, "openai", nil, "limit", "limit")
	r.ask("hello")
	// The server says four hours from its own now, which the test's clock
	// is past: the second refusal names no later time than the first.
	r.m.limit.wait.Now = func() time.Time { return r.clock }
	r.tick(4*time.Hour + time.Minute)
	r.pump(func() bool { return !r.m.turn.running && len(r.srv.requests()) == 2 })
	r.pump(func() bool { return r.m.status == "error" })
	if r.m.limit.wait.Pending() {
		t.Fatalf("waits again:\n%s", r.view())
	}
}

func TestLimitResumeOffIsSilent(t *testing.T) {
	off := false
	r := newLimitRig(t, "openai", &config.Config{LimitResume: &off}, "limit")
	r.ask("hello")
	if r.m.limit.wait.Pending() || strings.Contains(r.view(), "cancels") {
		t.Fatalf("waiting with limit_resume off:\n%s", r.view())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A refusal with no time in it takes the reset from the provider's quota.
func TestLimitResetComesFromQuota(t *testing.T) {
	t.Setenv("JANETCODE_OFFLINE", "")
	reset := time.Now().Add(2 * time.Hour)
	opts := fakeOptions(t)
	opts.Config = &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "https://api.z.ai/api/coding/paas/v4", APIKey: "k"}}}
	opts.Quota = &quota.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		body := `{"success":true,"data":{"limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":100,"nextResetTime":` +
			strconv.FormatInt(reset.UnixMilli(), 10) + `}]}}`
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	h := newHarnessFor(t, opts)
	opts.Agent.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}
	refused := &openai.APIError{Status: 429, Message: "Usage limit reached for 5 hour", Limit: &llm.UsageLimit{Window: "5-hour"}}
	h.runCmd(h.m.offerLimitResume(refused))
	if !h.m.limit.wait.Pending() {
		t.Fatalf("not waiting:\n%s", plain(h.m.View()))
	}
	// A lookup overtaken by esc is dropped.
	h.m.cancelLimit()
	cmd := h.m.offerLimitResume(refused)
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.runCmd(cmd)
	if h.m.limit.wait.Pending() {
		t.Fatal("a cancelled lookup armed the wait")
	}
}
