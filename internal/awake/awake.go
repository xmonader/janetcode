// Package awake keeps the machine from sleeping on its own while a turn
// runs, and lets go as soon as nothing runs. It only inhibits idle sleep:
// on Linux it takes systemd's "idle" lock and never "sleep" or lid-switch
// locks, because a blocking "sleep" lock would also stop a deliberate
// suspend or lid close, and on macOS caffeinate -i keeps system idle sleep
// off while lid sleep still works.
package awake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const defaultWhy = "janetcode is running a turn"

// Options customises a Keeper; the zero fields take the platform's real
// values. Tests set them to fake binaries and script runners.
type Options struct {
	GOOS       string
	LookPath   func(string) (string, error)
	Command    func(name string, args ...string) *exec.Cmd
	SystemdDir string
	Why        string
}

type child struct {
	cmd  *exec.Cmd
	pipe *os.File // parent end of the child's stdin pipe, nil on macOS
	done chan struct{}
	errb *tailBuf
}

// Keeper holds one inhibitor process for however many turns overlap.
// Acquire is reference counted and never waits on the inhibitor process.
type Keeper struct {
	opts Options
	off  bool

	mu     sync.Mutex
	refs   int
	gen    uint64
	cur    *child
	lastEr string
}

var (
	defaultOnce sync.Once
	defaultK    *Keeper
	offKeeper   = &Keeper{off: true}
)

// Default is the process-wide keeper front-ends share, so overlapping
// turns in different sessions share one inhibitor. Under go test it is
// switched off: a test binary never starts systemd-inhibit.
func Default() *Keeper {
	if testing.Testing() {
		return offKeeper
	}
	defaultOnce.Do(func() { defaultK = New(Options{}) })
	return defaultK
}

// New builds a keeper with injectable commands and paths.
func New(opts Options) *Keeper {
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	if opts.Command == nil {
		opts.Command = exec.Command
	}
	if opts.SystemdDir == "" {
		opts.SystemdDir = "/run/systemd/system"
	}
	if opts.Why == "" {
		opts.Why = defaultWhy
	}
	return &Keeper{opts: opts}
}

// Acquire holds the inhibitor until the returned function is called.
// The release function is safe to call more than once. Starting the
// process happens on a goroutine, so the turn never waits for it.
func (k *Keeper) Acquire() func() {
	if k == nil || k.off {
		return func() {}
	}
	k.mu.Lock()
	k.refs++
	if k.refs == 1 && k.cur == nil {
		k.gen++
		gen := k.gen
		go k.start(gen)
	}
	k.mu.Unlock()
	var once sync.Once
	return func() { once.Do(k.release) }
}

func (k *Keeper) release() {
	k.mu.Lock()
	if k.refs > 0 {
		k.refs--
	}
	if k.refs != 0 || k.cur == nil {
		k.mu.Unlock()
		return
	}
	c := k.cur
	k.cur = nil
	k.gen++ // invalidate a start still in flight from this hold
	k.mu.Unlock()
	k.stopChild(c)
}

func (k *Keeper) stopChild(c *child) {
	if c.pipe != nil {
		_ = c.pipe.Close() // EOF on stdin ends the helper, systemd-inhibit follows
	}
	// caffeinate does not read stdin, and a stuck child must not linger.
	_ = c.cmd.Process.Kill()
	go func() {
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
			_ = c.cmd.Process.Kill()
		}
	}()
}

// start prepares and launches the inhibitor off the caller's path. A
// missing binary, absent systemd or a failed start is recorded for the
// doctor and never surfaces in the conversation.
func (k *Keeper) start(gen uint64) {
	bin, pipes, err := k.launchCommand()
	if err != nil {
		k.mu.Lock()
		if k.gen == gen {
			k.lastEr = err.Error()
		}
		k.mu.Unlock()
		return
	}
	c := &child{cmd: bin, pipe: pipes[1], done: make(chan struct{}), errb: &tailBuf{max: 4096}}
	bin.Stdout = io.Discard
	bin.Stderr = c.errb
	bin.Env = append(childEnv(), bin.Env...)
	err = bin.Start()
	_ = pipes[0].Close() // the child holds the read end now
	if err != nil {
		_ = pipes[1].Close()
		k.mu.Lock()
		if k.gen == gen {
			k.lastEr = "could not start inhibitor: " + err.Error()
		}
		k.mu.Unlock()
		return
	}
	k.mu.Lock()
	if k.gen != gen || k.refs == 0 {
		k.mu.Unlock()
		_ = pipes[1].Close()
		_ = bin.Process.Kill()
		go bin.Wait()
		return
	}
	k.cur = c
	k.lastEr = ""
	k.mu.Unlock()
	go k.watch(c)
}

// launchCommand builds the platform's command with a pipe read end for
// its stdin (Linux). pipeW stays with us and is closed on release; Go's
// pipes are close-on-exec, so janetcode dying — even by SIGKILL — is the
// only thing that can end the pipe and let `cat` finish.
func (k *Keeper) launchCommand() (*exec.Cmd, [2]*os.File, error) {
	var pipes [2]*os.File
	switch k.opts.GOOS {
	case "linux":
		path, err := k.opts.LookPath("systemd-inhibit")
		if err != nil {
			return nil, pipes, errors.New("systemd-inhibit is not on PATH")
		}
		if st, err := os.Stat(k.opts.SystemdDir); err != nil || !st.IsDir() {
			return nil, pipes, fmt.Errorf("systemd is not running (%s missing)", k.opts.SystemdDir)
		}
		r, w, err := os.Pipe()
		if err != nil {
			return nil, pipes, fmt.Errorf("pipe: %w", err)
		}
		pipes = [2]*os.File{r, w}
		// Only "idle": a blocking "sleep" lock also blocks a deliberate
		// suspend and lid close. `cat` exits on stdin EOF when we die.
		cmd := k.opts.Command(path, "--what=idle", "--mode=block", "--who=janetcode", "--why="+k.opts.Why, "cat")
		cmd.Stdin = r
		return cmd, pipes, nil
	case "darwin":
		path, err := k.opts.LookPath("caffeinate")
		if err != nil {
			return nil, pipes, errors.New("caffeinate is not on PATH")
		}
		return k.opts.Command(path, "-i", "-w", strconv.Itoa(os.Getpid())), pipes, nil
	default:
		return nil, pipes, fmt.Errorf("keep-awake is not supported on %s", k.opts.GOOS)
	}
}

func (k *Keeper) watch(c *child) {
	err := c.cmd.Wait()
	close(c.done)
	if c.pipe != nil {
		_ = c.pipe.Close()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur != c {
		return // we already released and stopped it
	}
	k.cur = nil
	msg := stderrLine(c.errb.String())
	if err != nil {
		if msg != "" {
			k.lastEr = fmt.Sprintf("inhibitor exited (%v): %s", err, msg)
		} else {
			k.lastEr = fmt.Sprintf("inhibitor exited: %v", err)
		}
	} else if k.refs > 0 {
		k.lastEr = "inhibitor exited before the turn ended"
	}
}

// Report describes how idle-sleep prevention stands for /doctor. It
// probes Linux briefly with a real inhibitor over `true` (bounded by
// ctx and a 3-second ceiling) so a policy refusal shows up even when no
// turn is running. ok is false when keep-awake is wanted but cannot hold.
func (k *Keeper) Report(ctx context.Context) (detail string, ok bool) {
	if k == nil || k.off {
		return "off in tests", true
	}
	switch k.opts.GOOS {
	case "darwin":
		if _, err := k.opts.LookPath("caffeinate"); err != nil {
			return "caffeinate not found on PATH; idle sleep is not prevented during turns", false
		}
		detail = "caffeinate -i -w on PATH · prevents idle system sleep during turns; manual sleep and lid close unaffected"
		if le := k.lastErrNow(); le != "" {
			return detail + " · last failure: " + le, false
		}
		return detail, true
	case "linux":
		if _, err := k.opts.LookPath("systemd-inhibit"); err != nil {
			return "systemd-inhibit not on PATH; idle sleep is not prevented during turns", false
		}
		if st, err := os.Stat(k.opts.SystemdDir); err != nil || !st.IsDir() {
			return "systemd is not running (" + k.opts.SystemdDir + " missing); idle sleep is not prevented", false
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		path, _ := k.opts.LookPath("systemd-inhibit")
		cmd := k.opts.Command(path, "--what=idle", "--mode=block", "--who=janetcode", "--why=janetcode doctor check", "true")
		cmd.Env = append(childEnv(), cmd.Env...)
		cmd.Stdout = io.Discard
		errb := &tailBuf{max: 4096}
		cmd.Stderr = errb
		err := cmd.Run()
		if err != nil {
			msg := stderrLine(errb.String())
			if errors.Is(cctx.Err(), context.DeadlineExceeded) {
				return "systemd-inhibit check timed out after 3s", false
			}
			if msg != "" {
				return fmt.Sprintf("systemd-inhibit could not take an idle lock (%v): %s", err, msg), false
			}
			return fmt.Sprintf("systemd-inhibit could not take an idle lock: %v", err), false
		}
		detail = "systemd-inhibit --what=idle works · blocks idle sleep only, never manual suspend or lid close · held for whole turns (including permission prompts)"
		if le := k.lastErrNow(); le != "" {
			detail += " · earlier in this process: " + le
		}
		return detail, true
	default:
		return "not supported on " + k.opts.GOOS + " (Linux and macOS only)", true
	}
}

func (k *Keeper) lastErrNow() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.lastEr
}

// childEnv is the allowlist of what an inhibitor needs to find its bus and
// itself: no provider keys, tokens, or terminal settings.
func childEnv() []string {
	keep := map[string]bool{"PATH": true, "HOME": true, "XDG_RUNTIME_DIR": true, "DBUS_SESSION_BUS_ADDRESS": true}
	var out []string
	havePath := false
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if ok && keep[name] {
			if name == "PATH" {
				havePath = true
			}
			out = append(out, kv)
		}
	}
	if !havePath {
		out = append(out, "PATH=/usr/local/bin:/usr/bin:/bin")
	}
	return out
}

func stderrLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// tailBuf keeps the last max bytes written.
type tailBuf struct {
	max  int
	data []byte
}

func (b *tailBuf) Write(p []byte) (int, error) {
	n := len(p)
	b.data = append(b.data, p...)
	if over := len(b.data) - b.max; over > 0 {
		b.data = append([]byte(nil), b.data[over:]...)
	}
	return n, nil
}

func (b *tailBuf) String() string { return string(b.data) }
