// Live sessions: several conversations running at once behind one page.
// The front process (the one the user started) keeps a child janetcode per
// extra session (livechild.go) and serves each one under /s/<n>/
// (liveproxy.go). This file starts, watches, lists and stops them.
package webui

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// maxLive is how many children may run at once. Each is a whole janetcode,
// with its own MCP servers and its own spending cap.
const maxLive = 4

// The states a live session is listed in.
const (
	liveStarting = "starting"
	liveWorking  = "working"
	liveIdle     = "idle"
	liveNeeds    = "needs you"
	liveStopped  = "stopped"
)

var (
	liveStartLimit = 60 * time.Second
	liveStopLimit  = 8 * time.Second
)

// LiveLaunch is what a new live session is to be started with: what the
// front session runs under now, which may be narrower than the flags the
// process was started with and must not be widened again.
type LiveLaunch struct {
	// Resume is the id of an earlier session to open, "" for a new one.
	Resume                  string
	Provider, Model, Effort string
	ReadOnly, PlanMode      bool
	AutoApprove, AutoEdits  bool
	AutoMode                bool
	// Sandbox is the profile in force, "" when the shell is not confined.
	Sandbox          string
	DryRun, Explicit bool
}

// LiveOptions lets the server start live sessions.
type LiveOptions struct {
	// Command is the janetcode to run for one: the program and its
	// arguments. The server sets its directory, pipes and environment.
	Command func(LiveLaunch) *exec.Cmd
}

// liveStatus is what a session says about itself, and the list says about
// each.
type liveStatus struct {
	N       int    `json:"n"`
	Path    string `json:"path"`
	Title   string `json:"title"`
	Session string `json:"session"`
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
	// Turns counts the turns that ended and Ended says how the last did;
	// Unread is Ended while no visible page has shown it (unread.go).
	Turns  int    `json:"turns,omitempty"`
	Ended  string `json:"ended,omitempty"`
	Unread string `json:"unread,omitempty"`
}

type liveChild struct {
	n     int
	token string
	cmd   *exec.Cmd
	stdin io.WriteCloser
	log   *tail
	// exited is closed once the process is gone and reaped.
	exited chan struct{}

	// The rest is guarded by liveSet.mu.
	addr     string
	proxy    *httputil.ReverseProxy
	status   liveStatus
	stopping bool
	seen     int
}

type liveSet struct {
	mu       sync.Mutex
	next     int
	children map[int]*liveChild
	closed   bool
	polled   time.Time
	pollMu   sync.Mutex
	// selfSeen is liveChild.seen for the session at /.
	selfSeen int
}

// tail keeps the last few kilobytes a child wrote to stderr, which is
// where it says why it stopped. In memory only.
type tail struct {
	mu sync.Mutex
	b  []byte
}

const tailSize = 4096

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > tailSize {
		t.b = append(t.b[:0], t.b[len(t.b)-tailSize:]...)
	}
	return len(p), nil
}

// last is the end of what was written: up to three lines, with anything
// that looks like a secret or steers a terminal taken out.
func (t *tail) last() string {
	t.mu.Lock()
	text := string(t.b)
	t.mu.Unlock()
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	lines = lines[max(0, len(lines)-3):]
	out, _ := secret.Redact(textfmt.StripUnsafeANSI(strings.Join(lines, "\n")))
	return textfmt.Clip(out, 400)
}

// liveOff says why this server offers no live sessions, "" when it does.
func (s *server) liveOff() string {
	switch {
	case s.opts.Child != nil:
		return "Live sessions are started from the main one."
	case s.opts.Live == nil:
		return "Live sessions are not available here."
	case !loopbackAddr(s.opts.Addr):
		return "Live sessions need the web server on a loopback address (--web-addr)."
	case !s.opts.Workspace.Local():
		return "Live sessions are not offered while this session works on another host or container."
	}
	return ""
}

// childEnviron is the environment a child starts with. The front's own
// token stays behind.
func childEnviron(env []string, linkBase string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, tokenEnv) || strings.EqualFold(name, childEnv)
	})
	return append(env, childEnv+"="+linkBase)
}

// launch is what the session on screen runs under now.
func (s *server) launch(resume string) LiveLaunch {
	l := LiveLaunch{Resume: resume, Provider: s.provider()}
	if ag := s.opts.Agent; ag != nil {
		m := ag.Settings()
		l.Model, l.Effort = m.Model, m.Effort
		l.ReadOnly, l.PlanMode = m.ReadOnly, m.PlanMode
		l.AutoApprove, l.AutoEdits, l.AutoMode = m.AutoApprove, m.AutoEdits, m.AutoMode
		if ag.Sandbox.Enabled() {
			l.Sandbox = ag.Sandbox.ProfileName()
		}
	}
	if w := s.opts.Workspace; w != nil {
		l.DryRun = w.Overlay() != nil
		l.Explicit = w.Admission().Explicit()
	}
	return l
}

var errTooManyLive = fmt.Errorf("%d live sessions are running already; stop one first", maxLive)

// startLive starts a child and waits until it listens. A child that fails
// stays listed as stopped, with what it said.
func (s *server) startLive(resume string) (*liveChild, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("live session: making an access token: %w", err)
	}
	spec := s.launch(resume)

	ls := &s.live
	ls.mu.Lock()
	running := 0
	var stopped []int
	for n, c := range ls.children {
		if c.status.State == liveStopped {
			stopped = append(stopped, n)
		} else {
			running++
		}
	}
	if ls.closed || s.life.Err() != nil {
		ls.mu.Unlock()
		return nil, errors.New("the server is shutting down")
	}
	if running >= maxLive {
		ls.mu.Unlock()
		return nil, errTooManyLive
	}
	// Old failures are not kept forever.
	slices.Sort(stopped)
	for _, n := range stopped[:max(0, len(stopped)-maxLive+1)] {
		delete(ls.children, n)
	}
	// Numbers are never used again: a tab left on /s/2/ must not find
	// another conversation there.
	ls.next++
	c := &liveChild{n: ls.next, token: hex.EncodeToString(raw), log: &tail{}, exited: make(chan struct{})}
	c.status = liveStatus{N: c.n, Path: "/s/" + strconv.Itoa(c.n) + "/", Session: resume, State: liveStarting}
	if ls.children == nil {
		ls.children = map[int]*liveChild{}
	}
	ls.children[c.n] = c
	addr, err := s.spawn(c, spec)
	ls.mu.Unlock()
	if err != nil {
		s.liveFailed(c, err.Error())
		close(c.exited)
		return c, fmt.Errorf("live session: %w", err)
	}

	select {
	case at := <-addr:
		if at != "" {
			return c, nil
		}
		<-c.exited
	case <-time.After(liveStartLimit):
		_ = c.cmd.Process.Kill()
		<-c.exited
		s.liveFailed(c, "it did not start in time")
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return c, fmt.Errorf("the live session did not start: %s", c.status.Error)
}

// spawn runs the child's process. The channel gets its address once it
// listens, or "" if it ended first. Called with live.mu held, so that
// nothing can close the set between the check and the start.
func (s *server) spawn(c *liveChild, spec LiveLaunch) (<-chan string, error) {
	cmd := s.opts.Live.Command(spec)
	cmd.Dir = s.cwd()
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = childEnviron(env, s.baseURL()+"/s/"+strconv.Itoa(c.n))
	cmd.Stderr = c.log
	// A command the child left running can hold stderr open after it.
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c.cmd, c.stdin = cmd, stdin
	// A child that is already gone takes no token; reading its output is
	// what says why.
	_, _ = io.WriteString(stdin, c.token+"\n")

	addr := make(chan string, 1)
	go func() {
		lines := bufio.NewReader(stdout)
		told := false
		for !told {
			line, err := lines.ReadString('\n')
			if at, ok := strings.CutPrefix(strings.TrimSpace(line), readyPrefix); ok {
				if host, err := childHost(at); err == nil {
					s.liveUp(c, host)
					addr <- host
					told = true
				}
			}
			if err != nil {
				break
			}
		}
		// Nothing else it prints is read, but the pipe must not fill.
		_, _ = io.Copy(io.Discard, lines)
		err := cmd.Wait()
		why := c.log.last()
		if why == "" && err != nil {
			why = err.Error()
		}
		s.liveFailed(c, why)
		close(c.exited)
		if !told {
			addr <- ""
		}
	}()
	return addr, nil
}

// childHost is the host:port of the address a child announced, which has
// to be on this machine.
func childHost(at string) (string, error) {
	hostport, ok := strings.CutPrefix(at, "http://")
	if !ok || !loopbackAddr(hostport) {
		return "", fmt.Errorf("not a loopback address: %q", at)
	}
	if _, port, err := net.SplitHostPort(hostport); err != nil || port == "0" {
		return "", fmt.Errorf("no port: %q", at)
	}
	return hostport, nil
}

func (s *server) liveUp(c *liveChild, addr string) {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	c.addr, c.proxy = addr, childProxy(c.n, addr, c.token)
	c.status.State = liveIdle
}

// liveFailed marks a child stopped. One the user stopped leaves the list.
func (s *server) liveFailed(c *liveChild, why string) {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	c.proxy, c.addr = nil, ""
	c.status.State = liveStopped
	if c.stopping {
		delete(s.live.children, c.n)
		return
	}
	if why != "" || c.status.Error == "" {
		c.status.Error = why
	}
}

// stopLive ends a child and takes it off the list.
func (s *server) stopLive(n int) bool {
	s.live.mu.Lock()
	c := s.live.children[n]
	if c == nil {
		s.live.mu.Unlock()
		return false
	}
	if c.status.State == liveStopped {
		delete(s.live.children, n)
		s.live.mu.Unlock()
		return true
	}
	c.stopping = true
	s.live.mu.Unlock()
	end(c, liveStopLimit)
	return true
}

// end asks a child to leave by closing the pipe it watches, and kills it if
// it has not within limit.
func end(c *liveChild, limit time.Duration) {
	if c.stdin == nil {
		return
	}
	_ = c.stdin.Close()
	select {
	case <-c.exited:
	case <-time.After(limit):
		_ = c.cmd.Process.Kill()
		<-c.exited
	}
}

// closeLive stops every child as the server goes. A front that is killed
// runs none of this; the children see their pipes end.
func (s *server) closeLive() {
	s.live.mu.Lock()
	s.live.closed = true
	var all []*liveChild
	for _, c := range s.live.children {
		c.stopping = true
		all = append(all, c)
	}
	s.live.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range all {
		wg.Go(func() { end(c, liveStopLimit) })
	}
	wg.Wait()
}

// liveSelf is this process's own session as the list shows it.
func (s *server) liveSelf() liveStatus {
	st := liveStatus{Path: "/", State: liveIdle}
	s.mu.Lock()
	st.Turns, st.Ended = s.turns, s.ended
	switch {
	case s.pending != nil || s.asking != nil || s.secreting != nil:
		st.State = liveNeeds
	case s.running:
		st.State = liveWorking
	}
	s.mu.Unlock()
	if sess := s.sess(); sess != nil {
		st.Session = sess.Meta.ID
		st.Title = session.CleanTitle(sess.Title())
	}
	return st
}

func (s *server) liveSelfAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.liveSelf())
}

// pollEvery is how old the states of the children may be before they are
// asked again: several open pages share one round.
const pollEvery = time.Second

// pollLive asks each running child what it is doing. Nothing polls while no
// page asks for the list.
func (s *server) pollLive(ctx context.Context) {
	s.live.pollMu.Lock()
	defer s.live.pollMu.Unlock()
	if time.Since(s.live.polled) < pollEvery {
		return
	}
	s.live.mu.Lock()
	type ask struct {
		c           *liveChild
		addr, token string
	}
	var asks []ask
	for _, c := range s.live.children {
		if c.addr != "" {
			asks = append(asks, ask{c, c.addr, c.token})
		}
	}
	s.live.mu.Unlock()
	var wg sync.WaitGroup
	for _, a := range asks {
		wg.Go(func() {
			st, err := askChild(ctx, a.addr, a.token)
			if err != nil {
				return // busy or going: what it said last still stands
			}
			s.heard(a.c, st)
		})
	}
	wg.Wait()
	s.live.polled = time.Now()
}

// heard keeps what a child said about itself.
func (s *server) heard(c *liveChild, st liveStatus) {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	if c.addr != "" && slices.Contains([]string{liveWorking, liveIdle, liveNeeds}, st.State) {
		c.status.State, c.status.Title, c.status.Session = st.State, st.Title, st.Session
		c.status.Turns, c.status.Ended = st.Turns, st.Ended
	}
}

func askChild(ctx context.Context, addr, token string) (liveStatus, error) {
	var st liveStatus
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/live/self", nil)
	if err != nil {
		return st, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := childTransport.RoundTrip(req)
	if err != nil {
		return st, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return st, fmt.Errorf("state: %s", res.Status)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&st)
	return st, err
}

// liveList is the main session first, then the children by number.
func (s *server) liveList(ctx context.Context) []liveStatus {
	s.pollLive(ctx)
	list := []liveStatus{s.liveSelf()}
	s.live.mu.Lock()
	list[0].Unread = unread(list[0], s.live.selfSeen)
	for _, c := range s.live.children {
		st := c.status
		st.Unread = unread(st, c.seen)
		list = append(list, st)
	}
	s.live.mu.Unlock()
	slices.SortFunc(list, func(a, b liveStatus) int { return a.N - b.N })
	return list
}

// liveAPI is /api/live on the front: GET lists the live sessions, POST
// {"action":"start","resume":"<id>"} or {"action":"stop","n":2} changes
// them.
func (s *server) liveAPI(w http.ResponseWriter, r *http.Request) {
	reason := s.liveOff()
	if r.Method == http.MethodGet {
		list := s.liveList(r.Context())
		// A watcher is not told what the owner has yet to read.
		if s.controlView(clientID(r)).You == "observer" {
			for i := range list {
				list[i].Turns, list[i].Ended, list[i].Unread = 0, "", ""
			}
		}
		writeJSON(w, map[string]any{
			"offered": reason == "", "reason": reason, "max": maxLive,
			"dir": s.cwd(), "sessions": list,
		})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "GET or POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Action string `json:"action"`
		Resume string `json:"resume"`
		N      int    `json:"n"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	switch body.Action {
	case "stop":
		if !s.stopLive(body.N) {
			http.Error(w, "no such live session", http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]string{"ok": "1"})
	case "start":
		if reason != "" {
			http.Error(w, reason, http.StatusConflict)
			return
		}
		s.startOp(w, r, body.Resume)
	default:
		http.Error(w, `action must be "start" or "stop"`, http.StatusBadRequest)
	}
}

func (s *server) startOp(w http.ResponseWriter, r *http.Request, resume string) {
	if resume != "" {
		// The id becomes an argument, so it has to name a session of this
		// directory that exists.
		dir, err := session.Dir()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sess, _, err := session.Open(dir, resume)
		if err != nil {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
		if sess.Meta.Cwd != "" && !session.SameDir(sess.Meta.Cwd, s.cwd()) {
			http.Error(w, "that session belongs to a different directory", http.StatusBadRequest)
			return
		}
		resume = sess.Meta.ID
		// One that is live already is gone to, not opened twice.
		for _, st := range s.liveList(r.Context()) {
			if st.Session == resume && st.State != liveStopped {
				writeJSON(w, map[string]any{"path": st.Path, "n": st.N})
				return
			}
		}
	}
	c, err := s.startLive(resume)
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, errTooManyLive) {
			code = http.StatusConflict
		}
		http.Error(w, err.Error(), code)
		return
	}
	writeJSON(w, map[string]any{"path": c.status.Path, "n": c.n})
}
