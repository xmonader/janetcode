package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

const liveKeyID = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"

func TestLiveTailShowsOnlyWholeCleanLines(t *testing.T) {
	cases := []struct {
		name, in, want string
		cut, keyOpen   bool
	}{
		{name: "unfinished line waits", in: "one\ntwo\nthr", want: "one\ntwo"},
		{name: "no line yet", in: "Password: ", want: ""},
		{name: "last five", in: "1\n2\n3\n4\n5\n6\n7\n", want: "3\n4\n5\n6\n7"},
		{name: "colour and title", in: "\x1b[32mok\x1b[0m \x1b]0;t\x07done\n", want: "ok done"},
		{name: "progress bar", in: "get\n 10%\r 20%\r 30", want: "get\n 20%"},
		{name: "progress bar redrawn", in: "a\n\r10%\r55%\rfull\r\n", want: "a\nfull"},
		{name: "half a secret", in: "a\ntoken " + liveKeyID[:20], want: "a"},
		{name: "whole secret", in: "token " + liveKeyID + "\n", want: "token [redacted]"},
		{name: "secret split by colour", in: "ghp_\x1b[1m" + liveKeyID[4:] + "\n", want: "[redacted]"},
		{name: "secret cut at the start", in: liveKeyID[10:] + "\nnext\nb\nc\n", cut: true, want: "b\nc"},
		{name: "one huge line", in: strings.Repeat("x", 100), cut: true, want: ""},
		{name: "key block begun before the window", in: "IIEow\nMIIEsecretbody\n-----END RSA PRIVATE KEY-----\nafter\n", cut: true, want: "[redacted]\nafter"},
		{name: "key block still open", in: "IIEow\nMIIEsecretbody\nMOREsecret\n", cut: true, keyOpen: true, want: "[redacted]"},
		{name: "key block open in view", in: "a\n-----BEGIN PRIVATE KEY-----\nMIIEsecret\n", keyOpen: true, want: "a\n[redacted]"},
	}
	for _, c := range cases {
		if got := liveTail(c.in, c.cut, c.keyOpen); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	long := liveTail(strings.Repeat("é", 1000)+"\n", false, false)
	if !utf8.ValidString(long) || len(long) > liveLineBytes+len("…") {
		t.Errorf("long line: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
	if got := liveTail("a\xff\n", false, false); !utf8.ValidString(got) {
		t.Errorf("invalid bytes passed through: %q", got)
	}
}

func TestSwapBufferFollowsKeyBlocks(t *testing.T) {
	b := &swapBuffer{}
	b.Write([]byte("x\n-----BEGIN RSA PRIV"))
	b.Write([]byte("ATE KEY-----\n"))
	for range 500 {
		b.Write([]byte("MIIEowIBAAKCAQEAsecretsecretsecretsecretsecretsecret\n"))
	}
	window, written, open := b.liveWindow()
	if !open {
		t.Fatal("the block is open")
	}
	if got := liveTail(window, written > int64(len(window)), open); strings.Contains(got, "secret") {
		t.Fatalf("key body shown: %q", got)
	}
	b.Write([]byte("-----END RSA PRIVATE KEY-----\n"))
	if _, _, open = b.liveWindow(); open {
		t.Fatal("the block is closed")
	}
}

// liveRecorder collects updates, and fails one that arrives after Run.
type liveRecorder struct {
	mu   sync.Mutex
	got  []string
	over bool
	late bool
}

func (r *liveRecorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, s)
	r.late = r.late || r.over
}

func fastLive(t *testing.T, delay, every time.Duration) {
	t.Helper()
	d, e := liveDelay, liveEvery
	liveDelay, liveEvery = delay, every
	t.Cleanup(func() { liveDelay, liveEvery = d, e })
}

func runLive(t *testing.T, ctx context.Context, b Bash, command string) (string, *liveRecorder) {
	t.Helper()
	rec := &liveRecorder{}
	raw, _ := json.Marshal(map[string]any{"command": command})
	out, err := b.Run(WithLive(ctx, rec.add), raw)
	if err != nil && ctx.Err() == nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	rec.over = true
	rec.mu.Unlock()
	return out, rec
}

func TestBashReportsOutputWhileRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	fastLive(t, 20*time.Millisecond, 10*time.Millisecond)
	const command = `echo first; sleep 0.4; echo ` + liveKeyID + `; sleep 0.4; printf end`
	out, rec := runLive(t, context.Background(), Bash{Root: t.TempDir()}, command)
	if len(rec.got) < 2 || rec.got[0] != "first" || rec.got[len(rec.got)-1] != "first\n[redacted]" {
		t.Fatalf("updates %q", rec.got)
	}
	// The result is the one a run nobody watches gets.
	raw, _ := json.Marshal(map[string]any{"command": command})
	plain, err := Bash{Root: t.TempDir()}.Run(context.Background(), raw)
	if err != nil || plain != out {
		t.Fatalf("result changed by watching: %q vs %q (%v)", out, plain, err)
	}
	if rec.late {
		t.Fatal("an update arrived after the result")
	}
}

func TestBashQuickCommandReportsNothing(t *testing.T) {
	_, rec := runLive(t, context.Background(), Bash{Root: t.TempDir()}, "echo quick")
	if len(rec.got) != 0 {
		t.Fatalf("updates %q", rec.got)
	}
}

func TestBashLiveStopsWhenCancelledOrPromoted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	fastLive(t, 10*time.Millisecond, 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, rec := runLive(t, ctx, Bash{Root: t.TempDir()}, "while :; do echo y; sleep 0.02; done")
	n := len(rec.got)
	time.Sleep(50 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if n == 0 || len(rec.got) != n {
		t.Fatalf("updates %d then %d", n, len(rec.got))
	}

	run := &Running{}
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	go func() {
		for len(run.List()) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		run.PromoteLatest()
	}()
	_, promoted := runLive(t, context.Background(), Bash{Root: t.TempDir(), Jobs: jobs, Running: run},
		`i=0; while [ $i -lt 30 ]; do i=$((i+1)); echo $i; sleep 0.02; done`)
	time.Sleep(200 * time.Millisecond)
	promoted.mu.Lock()
	defer promoted.mu.Unlock()
	if len(promoted.got) == 0 || promoted.late {
		t.Fatalf("after promotion: %s late=%v", fmt.Sprint(promoted.got), promoted.late)
	}
}
