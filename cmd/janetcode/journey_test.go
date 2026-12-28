//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	journeyKeyPrefix = "sk-journey-"
	journeyKey       = journeyKeyPrefix + "good-4242"
	journeyWrongKey  = journeyKeyPrefix + "wrong-1717"
)

// Every text of janetcode's own that the journey waits for. The look of the
// interface changes more often than what it says, so these are single words
// or short phrases, never whole lines or positions. Anything that can be
// checked on disk or in a recorded request is checked there instead.
const (
	seeNotConnected  = "not connected"
	seeConnectDialog = "Connect"
	seeNameField     = "name, e.g."
	seeURLField      = "https://host/v1"
	seeKeyField      = "paste one key"
	seeHiddenKey     = "••••••••"
	seeAuthFailed    = "Authentication failed"
	seeOfferOldKey   = "leave empty to keep"
	seeModelPicker   = "Choose a model"
	seeEnterUses     = "uses " // followed by the highlighted model
	seeConnected     = "connected to"
	seeSaved         = "saved to"
	seePermission    = "No, and say why" // only the permission question offers it
	seeDenyReason    = "Why?"
	seeCancelled     = "cancelled"
	seeResumed       = "resumed"
	seeQuitArmed     = "again to quit"
)

// The keys the journey presses.
const (
	keyEnter = "\r"
	keyEsc   = "\x1b"
	keyCtrlC = "\x03"
	keyCtrlD = "\x04"
)

// TestTerminalJourney uses the real binary as a newcomer would: keys typed
// into a pty, the rendered screen read back, and a model server on
// loopback that says what each step needs.
func TestTerminalJourney(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary; not under -short")
	}
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "janetcode")
	args := []string{"build", "-o", bin}
	if raceEnabled {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Run("first run", func(t *testing.T) { t.Parallel(); journeyFirstRun(t, bin) })
	t.Run("refused key", func(t *testing.T) { t.Parallel(); journeyRefusedKey(t, bin) })
	t.Run("session", func(t *testing.T) { t.Parallel(); journeySession(t, bin) })
}

// journeyFirstRun starts with no configuration and no key, and adds a
// server of the newcomer's own through the dialog that opens by itself.
func journeyFirstRun(t *testing.T, bin string) {
	m := newJourneyModel(t)
	h := newJourneyHome(t, bin, m.url)
	p := h.start(t)
	m.connect(p, journeyKey)
	p.waitFor("model-beta", seeEnterUses+"model-alpha")
	p.keys(keyEnter)
	p.waitFor(seeConnected, seeSaved)

	st, err := os.Stat(h.config)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v, want 0600", st.Mode().Perm())
	}
	saved, _ := os.ReadFile(h.config)
	for _, want := range []string{"homelab", m.base, journeyKey, "model-alpha"} {
		if !strings.Contains(string(saved), want) {
			t.Errorf("the saved config lacks %q:\n%s", want, saved)
		}
	}

	p.enter("hello there")
	p.waitFor("Nothing to do.")
	if got := m.lastTurn().Model; got != "model-alpha" {
		t.Errorf("request model = %q", got)
	}
	p.quit("/quit" + keyEnter)
	p.mustNotHaveShown(journeyKeyPrefix)
	m.stayedHome()
}

// journeyRefusedKey has the server turn the first key down.
func journeyRefusedKey(t *testing.T, bin string) {
	m := newJourneyModel(t)
	h := newJourneyHome(t, bin, m.url)
	p := h.start(t)
	m.connect(p, journeyWrongKey)
	// Back on the key step, with the reason, and nothing to keep.
	p.waitFor(seeAuthFailed, "401", seeKeyField)
	if s := p.screen(); strings.Contains(s, seeOfferOldKey) {
		t.Errorf("the refused key is offered again:\n%s", s)
	}
	p.keys(journeyKey)
	p.waitFor(seeHiddenKey)
	p.keys(keyEnter)
	p.waitFor("model-alpha", "model-beta")
	p.keys(keyEnter)
	p.waitFor(seeConnected)
	saved, _ := os.ReadFile(h.config)
	if !strings.Contains(string(saved), journeyKey) || strings.Contains(string(saved), journeyWrongKey) {
		t.Errorf("saved config:\n%s", saved)
	}
	// ctrl+c asks before it quits.
	p.quit(keyCtrlC, keyCtrlC)
	p.mustNotHaveShown(journeyKeyPrefix)
	m.stayedHome()
}

// journeySession is an ordinary sitting with a configured server: each
// step carries on from the screen the one before left.
func journeySession(t *testing.T, bin string) {
	m := newJourneyModel(t)
	h := newJourneyHome(t, bin, m.url)
	writeJourneyFile(t, h.config, fmt.Sprintf(`{"provider":"homelab","model":"model-alpha","update_check":false,
		"providers":{"homelab":{"type":"openai","base_url":%q,"api_key":%q,"model":"model-alpha"}}}`, m.base, journeyKey))
	p := h.start(t)
	p.waitFor("model-alpha")

	step := func(name string, f func(t *testing.T)) {
		ok := t.Run(name, func(sub *testing.T) {
			old := p.t
			p.t = sub
			defer func() { p.t = old }()
			f(sub)
		})
		if !ok {
			t.FailNow()
		}
	}

	step("a turn", func(t *testing.T) {
		file := filepath.Join(h.project, "greeting.txt")
		p.enter("please write the greeting")
		// The server holds the rest of the reply back until this is seen.
		p.waitFor("I will start the greeting")
		close(m.release)
		p.waitFor("greeting.txt", seePermission)
		if _, err := os.Stat(file); err == nil {
			t.Fatal("the file was written before permission was given")
		}
		p.keys("y")
		p.waitFor("The greeting is written.")
		if b, err := os.ReadFile(file); err != nil || string(b) != "hello from the journey\n" {
			t.Fatalf("greeting.txt = %q, %v", b, err)
		}
	})

	step("deny with a reason", func(t *testing.T) {
		p.enter("now write the reserved file")
		p.waitFor("reserved.txt", seePermission)
		p.keys("n")
		p.waitFor(seeDenyReason)
		p.enter("that name belongs to someone else")
		p.waitFor("Understood, I will leave it.")
		if _, err := os.Stat(filepath.Join(h.project, "reserved.txt")); err == nil {
			t.Fatal("the denied file was written")
		}
		if got := m.lastTurn().toolResult(); !strings.Contains(got, "that name belongs to someone else") {
			t.Errorf("the model was told %q", got)
		}
	})

	step("cancel", func(t *testing.T) {
		p.enter("tell me an endless story")
		p.waitFor("Once upon a time")
		p.keys(keyEsc)
		select {
		case <-m.dropped:
		case <-time.After(journeyPatience):
			t.Fatalf("esc did not end the request:\n%s", p.screen())
		}
		p.waitFor(seeCancelled)
		p.enter("are you still there")
		p.waitFor("Still here.")
	})

	step("switch model", func(t *testing.T) {
		p.enter("/model")
		p.waitFor(seeModelPicker, "model-beta")
		p.keys("beta")
		p.waitFor(seeEnterUses + "model-beta")
		p.keys(keyEnter)
		p.waitFor(seeConnected)
		p.enter("which one are you")
		p.waitFor("I am the second one.")
		if got := m.lastTurn().Model; got != "model-beta" {
			t.Errorf("request model = %q, want model-beta", got)
		}
	})

	var id string
	step("quit", func(t *testing.T) {
		left := p.quit(keyCtrlD)
		found := regexp.MustCompile(`janetcode --resume (\S+)`).FindStringSubmatch(left)
		if found == nil || !strings.Contains(left, "I am the second one.") {
			t.Fatalf("left on the terminal:\n%s", left)
		}
		id = found[1]
	})

	p = h.start(t, "--resume", id)
	step("resume", func(t *testing.T) {
		p.waitFor(seeResumed, id, "please write the greeting", "The greeting is written.", "I am the second one.")
		p.enter("do you remember")
		p.waitFor("I remember the greeting.")
		if first := m.lastTurn().said("user"); !strings.Contains(first, "please write the greeting") {
			t.Errorf("the resumed request does not carry the earlier conversation: %q", first)
		}
		p.quit("/quit" + keyEnter)
	})
	m.stayedHome()
}

type journeyRequest struct {
	Model    string            `json:"model"`
	Tools    []json.RawMessage `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// said is everything role wrote in the request.
func (r journeyRequest) said(role string) string {
	var all []string
	for _, msg := range r.Messages {
		if msg.Role == role {
			all = append(all, string(msg.Content))
		}
	}
	return strings.Join(all, "\n")
}

// toolResult is the content of the last tool result sent.
func (r journeyRequest) toolResult() string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "tool" {
			return string(r.Messages[i].Content)
		}
	}
	return ""
}

// journeyModel is the OpenAI-compatible server. What it answers depends on
// the last thing the person asked, not on a count of requests, because the
// harness also asks for titles and notes of its own.
type journeyModel struct {
	t *testing.T
	// url is where it listens; base is what the newcomer types. The
	// mapped address is loopback that janetcode does not take for a local
	// server, so it asks for a key as it would for any other.
	url, base string
	release   chan struct{} // closed to finish the held reply
	dropped   chan struct{} // closed when the endless reply is abandoned

	mu      sync.Mutex
	turns   []journeyRequest
	outside []string
}

func newJourneyModel(t *testing.T) *journeyModel {
	m := &journeyModel{t: t, release: make(chan struct{}), dropped: make(chan struct{})}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	// Before Close, which waits for handlers: a failed run must not hang
	// on the reply being held back.
	t.Cleanup(srv.CloseClientConnections)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	m.url = srv.URL
	m.base = "http://[::ffff:127.0.0.1]:" + port + "/v1"
	return m
}

// connect walks the dialog from the provider list to sending key.
func (m *journeyModel) connect(p *journeyTerm, key string) {
	p.t.Helper()
	p.waitFor(seeNotConnected, seeConnectDialog)
	p.enter("custom openai") // the search leaves the one entry
	p.waitFor(seeNameField)
	p.enter("homelab")
	p.waitFor(seeURLField)
	p.enter(m.base)
	p.waitFor(seeKeyField)
	p.keys(key)
	p.waitFor(seeHiddenKey)
	p.keys(keyEnter)
}

func (m *journeyModel) lastTurn() journeyRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.turns) == 0 {
		m.t.Error("no turn reached the model")
		return journeyRequest{}
	}
	return m.turns[len(m.turns)-1]
}

// stayedHome fails if anything tried to reach another host.
func (m *journeyModel) stayedHome() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.outside) > 0 {
		m.t.Errorf("janetcode asked for other hosts: %q", m.outside)
	}
}

func (m *journeyModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Only the proxy setting brings a request for another host here.
	if r.Method == http.MethodConnect || r.URL.IsAbs() {
		m.mu.Lock()
		m.outside = append(m.outside, r.Method+" "+r.Host)
		m.mu.Unlock()
		http.Error(w, "no network in this test", http.StatusForbidden)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+journeyKey {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"bad key"}}`)
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		io.WriteString(w, `{"data":[{"id":"model-beta"},{"id":"model-alpha"}]}`)
	case "/v1/chat/completions":
		var req journeyRequest
		// Read to the end: only then does the server notice a client
		// that hangs up.
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil {
			m.t.Error(err)
		}
		m.reply(w, r, req)
	default:
		http.NotFound(w, r)
	}
}

func (m *journeyModel) reply(w http.ResponseWriter, r *http.Request, req journeyRequest) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(delta map[string]any, finish string) {
		choice := map[string]any{"index": 0, "delta": delta}
		if finish != "" {
			choice["finish_reason"] = finish
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{choice}, "usage": map[string]int{"prompt_tokens": 50, "completion_tokens": 5}})
		fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	say := func(text string) {
		send(map[string]any{"content": text}, "stop")
		io.WriteString(w, "data: [DONE]\n\n")
	}
	write := func(path, content string) {
		args, _ := json.Marshal(map[string]string{"path": path, "content": content})
		send(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_" + path, "type": "function",
			"function": map[string]string{"name": "write_file", "arguments": string(args)}}}}, "tool_calls")
		io.WriteString(w, "data: [DONE]\n\n")
	}
	if len(req.Tools) == 0 {
		say("A journey") // a title or a memory note, not a turn
		return
	}
	m.mu.Lock()
	m.turns = append(m.turns, req)
	m.mu.Unlock()

	// The newest thing the test asked for, and whether its tool call has
	// been answered already. A cancelled prompt and the one after it can
	// share a message, so the later of the two counts.
	ask, answered := "", false
	for i := len(req.Messages) - 1; i >= 0 && ask == ""; i-- {
		msg := req.Messages[i]
		if msg.Role == "tool" {
			answered = true
		}
		if msg.Role != "user" {
			continue
		}
		last := -1
		for _, want := range []string{"write the greeting", "write the reserved file", "endless story",
			"still there", "which one are you", "do you remember", "hello there"} {
			if at := strings.LastIndex(string(msg.Content), want); at > last {
				ask, last = want, at
			}
		}
	}
	switch ask {
	case "write the greeting":
		if answered {
			say("The greeting is written.")
			return
		}
		send(map[string]any{"content": "I will start the greeting"}, "")
		select {
		case <-m.release:
		case <-r.Context().Done():
			return
		}
		send(map[string]any{"content": " now."}, "")
		write("greeting.txt", "hello from the journey\n")
	case "write the reserved file":
		if answered {
			say("Understood, I will leave it.")
			return
		}
		write("reserved.txt", "mine\n")
	case "endless story":
		send(map[string]any{"content": "Once upon a time"}, "")
		<-r.Context().Done()
		close(m.dropped)
	case "still there":
		say("Still here.")
	case "which one are you":
		say("I am the second one.")
	case "do you remember":
		say("I remember the greeting.")
	case "hello there":
		say("Nothing to do.")
	default:
		say("I did not expect that.")
	}
}
