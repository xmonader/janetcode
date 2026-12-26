package webui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// A live session beside the main one is a second janetcode --web, a child
// of the process whose page asked for it. One process per session, because
// typed secrets, honeytokens, permission host rules, the sandbox, jobs and
// MCP servers are all process-wide.
//
// The child is told two things. JANETCODE_WEB_CHILD, the address its pages
// are served under, marks it as a child. Its access token arrives as the
// first line of stdin: an argument shows in ps, and the environment is what
// commands inherit. The pipe then stays open for as long as the front
// lives. Its end, however the front died, is the child's end too.

const childEnv = "JANETCODE_WEB_CHILD"

// readyPrefix starts the one line a child writes on stdout: where it
// listens. The token is not on it.
const readyPrefix = "janetcode-live "

// childGrace is how long a child whose front is gone has to stop its turn
// and close its session before it is ended anyway.
var childGrace = 10 * time.Second

// Child is this process's side of being a live session of another.
type Child struct {
	token string
	// linkBase is the public address of this session's page, through the
	// front: what a notification link opens.
	linkBase string
	gone     chan struct{}
}

// ChildFromEnv is nil when this process is not a child. It takes the token
// off stdin and leaves /dev/null in its place, so nothing that reads stdin
// later, and no command, gets the pipe. Call it before anything reads
// stdin.
func ChildFromEnv() (*Child, error) {
	base := os.Getenv(childEnv)
	if base == "" {
		return nil, nil
	}
	// Not for what the agent runs.
	_ = os.Unsetenv(childEnv)
	_ = os.Unsetenv(tokenEnv)
	pipe := os.Stdin
	null, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	os.Stdin = null
	token, err := readLine(pipe, 256)
	if err != nil || token == "" {
		return nil, fmt.Errorf("live session: no access token from the front process: %v", err)
	}
	// Once the front is gone, stderr is a pipe nobody reads: a write to it
	// must fail, not kill this process with a turn's commands running.
	// Notify and not Ignore, which commands would inherit.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	c := &Child{token: token, linkBase: strings.TrimRight(base, "/"), gone: make(chan struct{})}
	go func() {
		_, _ = io.Copy(io.Discard, pipe)
		close(c.gone)
		time.Sleep(childGrace)
		os.Exit(1)
	}()
	return c, nil
}

// readLine reads up to a newline one byte at a time, so nothing after it is
// taken.
func readLine(r io.Reader, limit int) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for len(b) < limit {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(b)), nil
			}
			b = append(b, one[0])
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("line too long")
}

// context ends with parent, or when the front process does.
func (c *Child) context(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		select {
		case <-c.gone:
		case <-ctx.Done():
		}
		cancel()
	}()
	return ctx, cancel
}

// ready tells the front where this child listens.
func (c *Child) ready(url string) {
	at, _, _ := strings.Cut(url, "/?")
	fmt.Fprintln(os.Stdout, readyPrefix+at)
}

// waitIdle gives a canceled turn the time to end its commands and write
// the session before the process exits under it.
func (s *server) waitIdle(limit time.Duration) {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if !s.isRunning() {
			return
		}
	}
}
