package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/verify"
)

// halfWriter plays a parent that starts a fork, changes a file of its own and
// ends its turn while the fork, which writes f.txt in two steps, stands
// between them until release is closed.
type halfWriter struct {
	mu            sync.Mutex
	parent, fork  int
	half, release chan struct{}
}

func (p *halfWriter) Name() string { return "fake" }

func (p *halfWriter) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	isFork := false
	for _, m := range req.Messages {
		isFork = isFork || m.Role == llm.RoleUser && strings.Contains(m.Text(), "write it in two steps")
	}
	p.mu.Lock()
	n := &p.parent
	if isFork {
		n = &p.fork
	}
	*n++
	step := *n
	p.mu.Unlock()
	if isFork {
		switch step {
		case 1:
			return toolCall("f1", "write_file", `{"path":"f.txt","content":"half\n"}`), nil
		case 2:
			close(p.half)
			select {
			case <-p.release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return toolCall("f2", "edit_file", `{"path":"f.txt","old_string":"half","new_string":"whole"}`), nil
		}
		return text("the file is written"), nil
	}
	if step == 1 {
		return toolCall("p0", "task", `{"description":"Write f","prompt":"write it in two steps","fork":true}`), nil
	}
	if step == 2 {
		<-p.half
		return toolCall("p1", "write_file", `{"path":"own.txt","content":"x\n"}`), nil
	}
	return text("done"), nil
}

func halfWritten(t *testing.T) (*Agent, *Task, *halfWriter) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX check command")
	}
	root := t.TempDir()
	p := &halfWriter{half: make(chan struct{}), release: make(chan struct{})}
	a := &Agent{Provider: p, Model: "m", System: "sys", AutoApprove: true, Log: &session.Memory{}}
	a.Verify = &verify.Runner{Cwd: root, Config: verify.Config{Commands: []string{"grep -q whole f.txt"}}}
	task := &Task{Parent: a}
	a.Tools = tool.NewRegistry(tool.WriteFile{Root: root}, tool.EditFile{Root: root}, task)
	t.Cleanup(func() { task.Close(context.Background()) })
	return a, task, p
}

// The checks read the files a fork is part way through writing, and the model
// was sent back to repair a failure that was gone a moment later.
func TestTheGateWaitsForAForkThatIsWriting(t *testing.T) {
	a, _, p := halfWritten(t)
	var mu sync.Mutex
	var evs []Event
	var once sync.Once
	go func() { // without the wait there is no notice to release it
		time.Sleep(3 * time.Second)
		once.Do(func() { close(p.release) })
	}()
	if err := a.Run(context.Background(), "go", func(e Event) {
		mu.Lock()
		evs = append(evs, e)
		mu.Unlock()
		if e.Kind == EvNotice && strings.Contains(e.Text, "the checks wait for") {
			once.Do(func() { close(p.release) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	n := notices(evs)
	if !strings.Contains(n, "verified") || strings.Contains(n, "sending the model back") {
		t.Fatalf("notices:\n%s", n)
	}
	if b, _ := os.ReadFile(filepath.Join(a.Verify.Cwd, "f.txt")); string(b) != "whole\n" {
		t.Fatalf("f.txt = %q", b)
	}
}

// A fork that takes too long does not hold the turn for ever. The checks run
// then, and say what they ran beside: a run of one prompt has no later turn to
// leave them to. They run again when the next turn ends.
func TestAForkThatTakesTooLongDoesNotStopTheChecks(t *testing.T) {
	old := forkWait
	forkWait = 100 * time.Millisecond
	defer func() { forkWait = old }()
	a, task, p := halfWritten(t)
	evs, emit := collect()
	if err := a.Run(context.Background(), "go", emit); err != nil {
		t.Fatal(err)
	}
	n := notices(*evs)
	if !strings.Contains(n, "verification failed") || !strings.Contains(n, "still changing files after") {
		t.Fatalf("notices:\n%s", n)
	}
	if c := strings.Count(n, "the checks wait for"); c != 1 {
		t.Errorf("waited %d times in one turn:\n%s", c, n)
	}
	close(p.release)
	task.Wait(context.Background())
	*evs = nil
	if err := a.Run(context.Background(), "and now?", emit); err != nil {
		t.Fatal(err)
	}
	if n := notices(*evs); !strings.Contains(n, "verified") {
		t.Fatalf("the checks did not run again:\n%s", n)
	}
}

// A fork that only reads is no reason to wait.
func TestTheGateDoesNotWaitForAForkThatReads(t *testing.T) {
	task, _, block := startFork(t, "Look around")
	defer close(block)
	if got := task.writingForks(); len(got) != 0 {
		t.Fatalf("a reading fork counts as writing: %v", got)
	}
}
