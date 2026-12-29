package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// A shell that stops reading its input (a long foreground command, a
// big paste) fills the pty's input buffer. Closing the socket must still
// end the handler and reap the shell; a write stuck on the pty used to
// keep the handler from ever reading the socket again, leaking the
// shell and both goroutines.
func TestTerminalHandlerEndsWhenTheShellStopsReading(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "deaf.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 1000\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", script)
	root := t.TempDir()
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(context.Background(), Options{Agent: &agent.Agent{Tools: tool.NewRegistry()}, Session: sess, Cwd: root})
	done := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.termAPI(w, r)
		close(done)
	}))
	defer ts.Close()

	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(ts.URL, "http")+"/api/term", nil)
	if err != nil {
		t.Fatal(err)
	}
	chunk, _ := json.Marshal(map[string]any{"type": "in", "data": strings.Repeat(strings.Repeat("x", 63)+"\n", 256)})
	// Far more than a pty's input buffer holds; nothing reads it.
	for i := 0; i < 64; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		err := ws.Write(ctx, websocket.MessageText, chunk)
		cancel()
		if err != nil {
			break
		}
	}
	ws.CloseNow()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the terminal handler is still running after its socket closed")
	}
}

// dialTerm opens a terminal as client.
func (e *ctlEnv) dialTerm(client string) (*websocket.Conn, *http.Response, error) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+termPath+"?client="+client, nil)
	if err == nil {
		e.t.Cleanup(func() { ws.CloseNow() })
	}
	return ws, res, err
}

// typeTerm sends keystrokes.
func typeTerm(t *testing.T, ws *websocket.Conn, keys string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"type": "in", "data": keys})
	if err := ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// readTerm returns what the terminal printed up to and including want, or
// up to the error that ended it.
func readTerm(t *testing.T, ws *websocket.Conn, want string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := ""
	for !strings.Contains(got, want) {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return got, err
		}
		var m struct{ Data string }
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		got += m.Data
	}
	return got, nil
}

// The terminal is a shell in the workspace, reached with a GET, and every
// GET was open: a page watching read-only could type into it.
func TestTerminalNeedsControlOfTheSession(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := newCtlEnv(t, time.Minute)
	e.open("watcher", "observer").next(t, "hello", func(env envelope) bool { return env.Type == "hello" })

	for _, client := range []string{"watcher", "bystander"} {
		if client == "bystander" {
			if code, out, _ := e.call("owner", "POST", "/api/control", `{"action":"acquire"}`); code != http.StatusOK {
				t.Fatalf("acquire: %d %s", code, out)
			}
		}
		ws, res, err := e.dialTerm(client)
		if err == nil {
			typeTerm(t, ws, "echo changed > f; echo do''ne\n")
			readTerm(t, ws, "done")
			b, _ := os.ReadFile(filepath.Join(e.s.cwd(), "f"))
			t.Fatalf("%s opened a terminal and wrote %q in the workspace", client, b)
		}
		if res == nil || res.StatusCode != http.StatusConflict {
			t.Fatalf("%s: %v %v, want 409", client, res, err)
		}
	}
}

// A terminal opened under control does not outlive it.
func TestTerminalClosesWhenControlMovesOn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the page has no terminal on Windows")
	}
	t.Setenv("SHELL", "/bin/sh")
	e := newCtlEnv(t, time.Minute)
	ws, _, err := e.dialTerm("laptop")
	if err != nil {
		t.Fatal(err)
	}
	typeTerm(t, ws, "echo re''ady\n")
	if got, err := readTerm(t, ws, "ready"); err != nil {
		t.Fatalf("the controller's own terminal: %q, %v", got, err)
	}
	if code, out, _ := e.call("phone", "POST", "/api/control", `{"action":"take"}`); code != http.StatusOK {
		t.Fatalf("take: %d %s", code, out)
	}
	typeTerm(t, ws, "echo changed > f; echo do''ne\n")
	got, err := readTerm(t, ws, "done")
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("after losing control: %q, %v; want the socket closed", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.s.cwd(), "f")); err == nil {
		t.Fatal("the shell ran what was typed after control moved on")
	}
}

// scriptTerm opens a terminal whose shell is script.
func scriptTerm(t *testing.T, script string) *websocket.Conn {
	t.Helper()
	sh := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
	ws, _, err := newCtlEnv(t, time.Minute).dialTerm("page")
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// A paste is one message. One past 32 KB closed the socket, and the shell
// with whatever ran in it.
func TestTerminalTakesALargePaste(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the page has no terminal on Windows")
	}
	const size = 200_000
	ws := scriptTerm(t, "stty raw -echo; echo ready; head -c 200000 | wc -c; echo counted; sleep 30")
	if got, err := readTerm(t, ws, "ready"); err != nil {
		t.Fatalf("%q, %v", got, err)
	}
	typeTerm(t, ws, strings.Repeat("x", size))
	if got, err := readTerm(t, ws, "counted"); err != nil || !strings.Contains(got, "200000") {
		t.Fatalf("after the paste the shell said %q, %v", got, err)
	}
}

// A character whose bytes come in two reads reached the page as
// replacement characters.
func TestTerminalKeepsACharacterSplitBetweenReads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the page has no terminal on Windows")
	}
	// The script waits for a key between the halves, so they are two reads
	// however slow the machine is.
	ws := scriptTerm(t, `stty raw -echo; printf 'ready\342\202'; head -c 1 >/dev/null; printf '\254 done'; sleep 30`)
	got, err := readTerm(t, ws, "ready")
	if err != nil {
		t.Fatalf("%q, %v", got, err)
	}
	typeTerm(t, ws, "k")
	rest, err := readTerm(t, ws, "done")
	if got += rest; err != nil || got != "ready€ done" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestWholeRunes(t *testing.T) {
	for in, want := range map[string]int{
		"": 0, "ab": 2, "a€": 4, "a\xe2\x82": 1, "\xe2": 0, "a\xf0\x9f\x98": 1, "a\U0001F600": 5,
		"a\xff": 2, "\x82\x82\x82\x82\x82": 5, "\xe2a": 2, "a\xe2\x82\xac\xe2": 4,
	} {
		if got := wholeRunes([]byte(in)); got != want {
			t.Errorf("wholeRunes(%q) = %d, want %d", in, got, want)
		}
	}
}
