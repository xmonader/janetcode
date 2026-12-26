package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// helperEnv turns a run of the test binary into a live child, or into a
// front process to be killed.
const (
	helperEnv  = "JANETCODE_TEST_LIVE_HELPER"
	helperRoot = "JANETCODE_TEST_LIVE_ROOT"
)

func helperCommand(role, root string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestLiveHelperProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), helperEnv+"="+role, helperRoot+"="+root)
	return cmd
}

func testLiveOptions(root string) *LiveOptions {
	return &LiveOptions{Command: func(l LiveLaunch) *exec.Cmd {
		return helperCommand("child", root, l.Resume)
	}}
}

// TestLiveHelperProcess is not a test: it is the other process of the ones
// below.
func TestLiveHelperProcess(t *testing.T) {
	root := os.Getenv(helperRoot)
	switch os.Getenv(helperEnv) {
	case "child":
		liveHelperChild(root)
	case "front":
		s := newServer(context.Background(), Options{Addr: "127.0.0.1:1", Cwd: root, Live: testLiveOptions(root)})
		c, err := s.startLive("")
		if err != nil {
			fmt.Println("front-error " + err.Error())
			os.Exit(1)
		}
		s.pollLive(context.Background())
		s.live.mu.Lock()
		fmt.Printf("front-ready %s %s\n", c.addr, c.status.Session)
		s.live.mu.Unlock()
		time.Sleep(time.Minute)
		os.Exit(1)
	default:
		t.Skip("only runs as a helper of the live-session tests")
	}
}

func liveHelperChild(root string) {
	fail := func(why string) {
		fmt.Fprintln(os.Stderr, "helper: "+why)
		os.Exit(1)
	}
	inherited := os.Getenv(tokenEnv)
	child, err := ChildFromEnv()
	if err != nil || child == nil {
		fail(fmt.Sprint("no child: ", err))
	}
	if inherited != "" {
		fail("the front's token was inherited")
	}
	for _, v := range append(os.Environ(), os.Args...) {
		if strings.Contains(v, child.token) || strings.HasPrefix(v, childEnv+"=") {
			fail("the token or the marker is where commands or ps can see it")
		}
	}
	dir, err := session.Dir()
	if err != nil {
		fail(err.Error())
	}
	var sess *session.Session
	var history []llm.Message
	if id := os.Args[len(os.Args)-1]; id != "" && id != "--" {
		sess, history, err = session.Open(dir, id)
	} else if sess, err = session.New(dir, root, "fake", "m"); err == nil {
		err = sess.EnsureWritten()
	}
	if err != nil {
		fail(err.Error())
	}
	if err := sess.Acquire(); err != nil {
		fail(err.Error())
	}
	ag := &agent.Agent{
		Provider: &scripted{responses: []*llm.Response{
			{StopReason: llm.StopToolUse, Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{
				{Type: llm.BlockToolUse, ID: "c1", Name: "write_file", Input: json.RawMessage(`{"path":"asked.txt","content":"x"}`)},
			}}},
			{StopReason: llm.StopEndTurn, Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "done"}}}},
		}},
		Tools: tool.NewRegistry(tool.WriteFile{Root: root}),
		Model: "m", Log: sess, Root: root, Messages: history,
	}
	if err := Run(context.Background(), Options{Child: child, Agent: ag, Session: sess, Provider: "fake", Cwd: root}); err != nil {
		fail(err.Error())
	}
	os.Exit(0)
}

type liveRig struct {
	t    *testing.T
	s    *server
	ts   *httptest.Server
	root string
}

func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	root := t.TempDir()
	t.Setenv(tokenEnv, "front-token")
	s := newServer(context.Background(), Options{Addr: "127.0.0.1:8787", Token: "front-token", Cwd: root, Live: testLiveOptions(root)})
	ts := httptest.NewServer(s.handler())
	t.Cleanup(func() { s.closeLive(); ts.Close() })
	return &liveRig{t, s, ts, root}
}

func (r *liveRig) do(method, path, body string, header map[string]string) (int, string, http.Header) {
	r.t.Helper()
	req, err := http.NewRequest(method, r.ts.URL+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	if header == nil {
		header = map[string]string{"Authorization": "Bearer front-token"}
	}
	for k, v := range header {
		if k == "Host" {
			req.Host = v
		}
		req.Header.Set(k, v)
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	var b []byte
	if res.StatusCode != http.StatusSwitchingProtocols && !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ = io.ReadAll(res.Body)
	}
	return res.StatusCode, string(b), res.Header
}

func (r *liveRig) start(body string) string {
	r.t.Helper()
	code, out, _ := r.do("POST", "/api/live", body, nil)
	var got struct{ Path string }
	if code != 200 || json.Unmarshal([]byte(out), &got) != nil {
		r.t.Fatalf("start = %d %s", code, out)
	}
	return got.Path
}

func (r *liveRig) list() []liveStatus {
	r.t.Helper()
	r.s.live.pollMu.Lock()
	r.s.live.polled = time.Time{}
	r.s.live.pollMu.Unlock()
	_, out, _ := r.do("GET", "/api/live", "", nil)
	var got struct{ Sessions []liveStatus }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		r.t.Fatal(err, out)
	}
	return got.Sessions
}

func (r *liveRig) waitState(n int, state string) liveStatus {
	r.t.Helper()
	var last []liveStatus
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		last = r.list()
		for _, st := range last {
			if st.N == n && st.State == state {
				return st
			}
		}
	}
	r.t.Fatalf("session %d never %q: %+v", n, state, last)
	return liveStatus{}
}

// Two children run at once; a permission asked in one is answered there and
// only there; a stopped or crashed one does not take the front with it.
func TestLiveSessionsRunApart(t *testing.T) {
	r := newLiveRig(t)
	one, two := r.start(`{"action":"start"}`), r.start(`{"action":"start"}`)
	if one != "/s/1/" || two != "/s/2/" {
		t.Fatalf("paths %q %q", one, two)
	}
	for _, p := range []string{one, two} {
		if code, out, _ := r.do("POST", p+"api/prompt", `{"text":"write it"}`, nil); code != 200 {
			t.Fatalf("prompt = %d %s", code, out)
		}
	}
	r.waitState(1, liveNeeds)
	r.waitState(2, liveNeeds)

	// The stream comes through at once, with the card of that session.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", r.ts.URL+two+"events", nil)
	req.Header.Set("Authorization", "Bearer front-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(make([]byte, 1<<20), 1<<20)
	for !strings.Contains(lines.Text(), `"permission"`) {
		if !lines.Scan() {
			t.Fatal("the stream did not carry the permission request: ", lines.Err())
		}
	}

	var state struct{ Permission struct{ ID string } }
	_, out, _ := r.do("GET", two+"api/state", "", nil)
	if err := json.Unmarshal([]byte(out), &state); err != nil || state.Permission.ID == "" {
		t.Fatalf("no pending permission in %s", out)
	}
	if code, out, _ := r.do("POST", two+"api/permission", `{"decision":"allow","id":"`+state.Permission.ID+`"}`, nil); code != 200 {
		t.Fatalf("answer = %d %s", code, out)
	}
	r.waitState(2, liveIdle)
	r.waitState(1, liveNeeds)

	// The fourth is the last.
	r.start(`{"action":"start"}`)
	r.start(`{"action":"start"}`)
	if code, out, _ := r.do("POST", "/api/live", `{"action":"start"}`, nil); code != http.StatusConflict {
		t.Errorf("a fifth = %d %s", code, out)
	}

	// Stopping takes it off the list; a crash leaves it there with why.
	if code, out, _ := r.do("POST", "/api/live", `{"action":"stop","n":3}`, nil); code != 200 {
		t.Fatalf("stop = %d %s", code, out)
	}
	r.s.live.mu.Lock()
	crashed := r.s.live.children[4]
	r.s.live.mu.Unlock()
	if err := crashed.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if st := r.waitState(4, liveStopped); st.Error == "" {
		t.Error("a crashed session says nothing about why")
	}
	if code, out, _ := r.do("GET", "/s/4/", "", nil); code != 404 || !strings.Contains(out, "has stopped") {
		t.Errorf("the page of a crashed session = %d %s", code, out)
	}
	if code, _, _ := r.do("GET", "/s/4/api/state", "", nil); code != http.StatusBadGateway {
		t.Errorf("the API of a crashed session = %d", code)
	}
	var ns []int
	for _, st := range r.list() {
		ns = append(ns, st.N)
	}
	if !slices.Equal(ns, []int{0, 1, 2, 4}) {
		t.Errorf("listed %v", ns)
	}
}

// An earlier session opens live beside the current one, and one that is
// live already is gone to, not opened twice.
func TestLiveResume(t *testing.T) {
	r := newLiveRig(t)
	dir, err := session.Dir()
	if err != nil {
		t.Fatal(err)
	}
	old, err := session.New(dir, r.root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := old.EnsureWritten(); err != nil {
		t.Fatal(err)
	}
	body := `{"action":"start","resume":"` + old.Meta.ID + `"}`
	if a, b := r.start(body), r.start(body); a != "/s/1/" || b != a {
		t.Errorf("paths %q %q", a, b)
	}
	if st := r.waitState(1, liveIdle); st.Session != old.Meta.ID {
		t.Errorf("session %q, want %q", st.Session, old.Meta.ID)
	}
	if code, out, _ := r.do("POST", "/api/live", `{"action":"start","resume":"--yolo"}`, nil); code != 404 {
		t.Errorf("an id that names no session = %d %s", code, out)
	}
}

func TestLiveTerminalAndShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pseudo-terminal")
	}
	t.Setenv("SHELL", "/bin/sh")
	r := newLiveRig(t)
	path := r.start(`{"action":"start"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.ts.URL, "http")+path+"api/term",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer front-token"}, "Origin": {r.ts.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"in","data":"echo term-$((40+2))\n"}`)); err != nil {
		t.Fatal(err)
	}
	for seen := ""; !strings.Contains(seen, "term-42"); {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err, seen)
		}
		seen += string(b)
	}
	r.s.live.mu.Lock()
	c := r.s.live.children[1]
	addr := c.addr
	r.s.live.mu.Unlock()
	r.s.closeLive()
	if _, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		t.Error("the child still listens after the server closed it")
	}
}

// Every way into /s/ is authenticated as the front's own routes are, and
// nothing that fails gets as far as the child.
func TestLiveProxyAdmitsOnlyTheOwner(t *testing.T) {
	var got []*http.Request
	back := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Clone(context.Background()))
		http.SetCookie(w, &http.Cookie{Name: "planted", Value: "1", Path: "/"})
		w.Header().Set("Location", r.URL.Query().Get("to"))
		w.WriteHeader(http.StatusSeeOther)
	}))
	defer back.Close()
	sess, err := session.New(t.TempDir(), t.TempDir(), "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(context.Background(), Options{Addr: "127.0.0.1:8787", Token: "front-token", Session: sess})
	addr := strings.TrimPrefix(back.URL, "http://")
	s.live.children = map[int]*liveChild{1: {n: 1, proxy: childProxy(1, addr, "child-token")}}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	r := &liveRig{t: t, s: s, ts: ts}
	link, _, err := s.createGuestLink()
	if err != nil {
		t.Fatal(err)
	}
	guest := strings.Trim(strings.TrimPrefix(link, "/guest/"), "/")
	cookie := cookieName("front-token") + "=front-token"
	upgrade := func(extra ...string) map[string]string {
		h := map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}
		for i := 0; i < len(extra); i += 2 {
			h[extra[i]] = extra[i+1]
		}
		return h
	}
	for _, c := range []struct {
		name, method, path string
		header             map[string]string
		want               int
	}{
		{"page", "GET", "/s/1/", map[string]string{}, 401},
		{"api", "GET", "/s/1/api/state", map[string]string{}, 401},
		{"post", "POST", "/s/1/api/permission", map[string]string{}, 401},
		{"delete", "DELETE", "/s/1/api/state", map[string]string{}, 401},
		{"stream", "GET", "/s/1/events", map[string]string{}, 401},
		{"socket", "GET", "/s/1/api/term", upgrade(), 401},
		{"child token", "GET", "/s/1/api/state", map[string]string{"Authorization": "Bearer child-token"}, 401},
		{"guest bearer", "GET", "/s/1/api/state", map[string]string{"Authorization": "Bearer " + guest}, 401},
		{"guest path", "GET", "/guest/" + guest + "/s/1/api/state", map[string]string{}, 403},
		{"cross-site post", "POST", "/s/1/api/prompt", map[string]string{"Cookie": cookie, "Origin": "https://evil.example"}, 403},
		{"cross-site fetch", "GET", "/s/1/page/x/1", map[string]string{"Cookie": cookie, "Sec-Fetch-Site": "cross-site"}, 403},
		{"cross-site socket", "GET", "/s/1/api/term", upgrade("Cookie", cookie, "Origin", "http://localhost:9999"), 403},
		{"rebound host", "GET", "/s/1/api/state", map[string]string{"Cookie": cookie, "Host": "evil.example"}, 403},
		{"child guest link", "GET", "/s/1/guest/x/", nil, 404},
		{"child share", "POST", "/s/1/api/guest", nil, 404},
		{"child list", "POST", "/s/1/api/live", nil, 404},
		{"no such child", "GET", "/s/2/api/state", nil, 502},
		{"second spelling", "GET", "/s/01/api/state", nil, 404},
		{"not a number", "GET", "/s/127.0.0.1:80/api/state", nil, 404},
		{"cookie picks no child", "GET", "/s/2/api/state", map[string]string{"Cookie": cookie + "; janetcode_live=1"}, 502},
	} {
		code, _, _ := r.do(c.method, c.path, "", c.header)
		if code != c.want {
			t.Errorf("%s: %s %s = %d, want %d", c.name, c.method, c.path, code, c.want)
		}
	}
	if len(got) != 0 {
		t.Fatalf("%d refused requests reached the child, first %s", len(got), got[0].URL)
	}

	code, _, h := r.do("GET", "/s/1/api/state?token=front-token&ticket=t&q=1&to=/x", "",
		map[string]string{"Cookie": cookie + "; " + clientCookie + "=web-abc", "Origin": ts.URL, "Sec-Fetch-Site": "same-origin"})
	if code != 303 || len(got) != 1 {
		t.Fatalf("the owner = %d, reached the child %d times", code, len(got))
	}
	in := got[0]
	if in.Header.Get("Authorization") != "Bearer child-token" || in.Host != addr || in.URL.Path != "/api/state" || in.URL.RawQuery != "q=1&to=%2Fx" {
		t.Errorf("sent on as %s %s?%s auth %q", in.Host, in.URL.Path, in.URL.RawQuery, in.Header.Get("Authorization"))
	}
	for _, k := range []string{"Cookie", "Origin", "Sec-Fetch-Site"} {
		if v := in.Header.Get(k); v != "" {
			t.Errorf("%s reached the child: %q", k, v)
		}
	}
	if in.Header.Get(clientHeader) != "web-abc" {
		t.Errorf("client id %q", in.Header.Get(clientHeader))
	}
	if h.Get("Set-Cookie") != "" || h.Get("Location") != "/s/1/x" {
		t.Errorf("cookie %q location %q", h.Get("Set-Cookie"), h.Get("Location"))
	}
	for _, to := range []string{"https://evil.example/", "//evil.example/", "/../api/state"} {
		if _, _, h := r.do("GET", "/s/1/api/state?to="+to, "", nil); h.Get("Location") != "" {
			t.Errorf("redirect to %q passed as %q", to, h.Get("Location"))
		}
	}
}

// Off loopback the feature is not there, and says why.
func TestLiveNeedsLoopback(t *testing.T) {
	s := newServer(context.Background(), Options{Addr: "0.0.0.0:8787", Live: testLiveOptions(t.TempDir())})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/live", strings.NewReader(`{"action":"start"}`))
	s.handler().ServeHTTP(w, req)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "loopback") {
		t.Fatalf("start off loopback = %d %s", w.Code, w.Body)
	}
}

func TestLiveLastErrorIsCleaned(t *testing.T) {
	var log tail
	fmt.Fprintf(&log, "%s\none\ntwo\n\x1b]0;title\x07bad key ghp_%s\n", strings.Repeat("x", 2*tailSize), strings.Repeat("a1", 18))
	got := log.last()
	if strings.ContainsAny(got, "\x1b\x07") || strings.Contains(got, "a1a1a1") || !strings.Contains(got, "bad key") || strings.Contains(got, "xxx") {
		t.Errorf("last = %q", got)
	}
}

// A front that is killed takes its children with it, and they leave no
// session held.
func TestLiveChildEndsWithAKilledFront(t *testing.T) {
	front := helperCommand("front", t.TempDir())
	out, err := front.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	front.Stderr = io.Discard
	if err := front.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = front.Process.Kill(); _ = front.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	f := strings.Fields(line)
	if err != nil || len(f) != 3 || f[0] != "front-ready" {
		t.Fatalf("front said %q %v", line, err)
	}
	addr, id := f[1], f[2]
	dir, err := session.Dir()
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := session.Open(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	var held *session.LeasedError
	if err := sess.Acquire(); !errors.As(err, &held) {
		t.Fatalf("the child does not hold its session: %v", err)
	}
	if err := front.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(childGrace); ; time.Sleep(50 * time.Millisecond) {
		c, dialErr := net.DialTimeout("tcp", addr, time.Second)
		if dialErr == nil {
			c.Close()
		} else if sess.Acquire() == nil {
			sess.Release()
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the child outlived its front (listening: %v)", dialErr == nil)
		}
	}
}
