package tool

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/evidence"
)

func timeoutBash(t *testing.T) (Bash, *Jobs) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	jobs := &Jobs{Dir: t.TempDir()}
	t.Cleanup(jobs.KillAll)
	return Bash{Root: t.TempDir(), Jobs: jobs, DefaultTimeout: 300 * time.Millisecond, NoIdleBound: true}, jobs
}

func runBash(t *testing.T, ctx context.Context, b Bash, in map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(in)
	out, err := b.Run(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A command that reaches its timeout goes on as a job, keeping what it has
// done, and its result is not read as a finished run.
func TestTimeoutMovesTheCommandToAJob(t *testing.T) {
	b, jobs := timeoutBash(t)
	out := runBash(t, context.Background(), b, map[string]any{"command": "echo begun; sleep 1; echo finished"})
	for _, want := range []string{"Still running after 300ms", "background job 1", "Output so far:\nbegun", "stopped after 1h0m0s"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %q", want, out)
		}
	}
	if evidence.Unfinished(out) == "" {
		t.Fatalf("read as a finished run: %q", out)
	}
	job, err := jobs.Wait(context.Background(), 1)
	if err != nil || job.Exit != 0 || !job.TimedOut {
		t.Fatalf("job = %+v, %v", job, err)
	}
	if log, _ := jobs.Output(1, 0); !strings.Contains(log, "begun") || !strings.Contains(log, "finished") {
		t.Fatalf("log = %q", log)
	}
}

// Where adoption would be wrong the command is killed as before.
func TestTimeoutStillKills(t *testing.T) {
	for name, c := range map[string]struct {
		in     map[string]any
		change func(*Bash)
		ctx    func() context.Context
		hint   string
	}{
		"short timeout asked for": {in: map[string]any{"command": "sleep 30", "timeout_ms": 200}},
		"server by its command":   {in: map[string]any{"command": "sleep 30 # npm run dev"}, hint: "background: true"},
		"server by its output":    {in: map[string]any{"command": "echo listening on :8000; sleep 30"}, hint: "background: true"},
		"subagent":                {in: map[string]any{"command": "sleep 30"}, change: func(b *Bash) { b.KillOnTimeout = true }},
		"harness's own command": {in: map[string]any{"command": "sleep 30"},
			ctx: func() context.Context { return WithTimeoutKill(context.Background()) }},
		"inline check": {in: map[string]any{"command": "sh <<EOF\nsleep 30\nEOF"}},
		"runaway output": {in: map[string]any{"command": "head -c 9000000 /dev/zero; sleep 30", "timeout_ms": 2000},
			change: func(b *Bash) { b.DefaultTimeout = 2 * time.Second }},
	} {
		t.Run(name, func(t *testing.T) {
			b, jobs := timeoutBash(t)
			b.NoIdleBound = false
			if c.change != nil {
				c.change(&b)
			}
			ctx := context.Background()
			if c.ctx != nil {
				ctx = c.ctx()
			}
			out := runBash(t, ctx, b, c.in)
			if !strings.Contains(out, "and was killed]") || !strings.Contains(out, c.hint) || len(jobs.List()) != 0 {
				t.Fatalf("jobs %d: %.600q", len(jobs.List()), out)
			}
		})
	}
}

// A timeout at or above the default is a long build's, not a bound.
func TestTimeoutAskedAtTheDefaultStillMoves(t *testing.T) {
	b, _ := timeoutBash(t)
	out := runBash(t, context.Background(), b, map[string]any{"command": "sleep 30", "timeout_ms": 400})
	if !strings.Contains(out, "background job 1") {
		t.Fatalf("%q", out)
	}
}

// Commands moved at their timeout are few: a rerun hanging command does
// not pile up, and one that ends frees its place.
func TestTimeoutJobsAreCapped(t *testing.T) {
	b, jobs := timeoutBash(t)
	for i := 0; i < maxTimedOutJobs; i++ {
		if out := runBash(t, context.Background(), b, map[string]any{"command": "sleep 30"}); !strings.Contains(out, "background job") {
			t.Fatalf("%d: %q", i, out)
		}
	}
	if out := runBash(t, context.Background(), b, map[string]any{"command": "sleep 30"}); !strings.Contains(out, "and was killed]") {
		t.Fatalf("past the cap: %q", out)
	}
	if err := jobs.Kill(1); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Wait(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if out := runBash(t, context.Background(), b, map[string]any{"command": "sleep 30"}); !strings.Contains(out, "background job") {
		t.Fatalf("after one ended: %q", out)
	}
}

// A moved command does not run for ever, and cannot fill the disk.
func TestTimeoutJobsAreBounded(t *testing.T) {
	life, size := timedOutLifetime, timedOutMaxOutput
	defer func() { timedOutLifetime, timedOutMaxOutput = life, size }()
	for name, command := range map[string]string{
		"lifetime": "sleep 30",
		"output":   "sleep 0.5; while :; do echo xxxxxxxxxxxxxxxx; sleep 0.01; done",
	} {
		t.Run(name, func(t *testing.T) {
			timedOutLifetime, timedOutMaxOutput = time.Hour, 200
			if name == "lifetime" {
				timedOutLifetime = 500 * time.Millisecond
			}
			b, jobs := timeoutBash(t)
			runBash(t, context.Background(), b, map[string]any{"command": command})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			job, err := jobs.Wait(ctx, 1)
			if err != nil || !job.Killed {
				t.Fatalf("job = %+v, %v", job, err)
			}
		})
	}
}

// A cancelled turn still kills: cancel is not a timeout.
func TestCancelDoesNotMoveTheCommand(t *testing.T) {
	b, jobs := timeoutBash(t)
	for name, ctx := range map[string]func() (context.Context, context.CancelFunc){
		"cancel": func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			return ctx, cancel
		},
		"turn's deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 100*time.Millisecond)
		},
	} {
		c, cancel := ctx()
		raw, _ := json.Marshal(map[string]any{"command": "sleep 30"})
		_, _ = b.Run(c, raw)
		cancel()
		if len(jobs.List()) != 0 {
			t.Fatalf("%s: a job was left behind", name)
		}
	}
}
