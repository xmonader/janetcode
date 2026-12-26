package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/tool"
)

// A fork shares the session's tree, but not what it was shown: a diff a
// command returns to the fork must not let the parent's write_file pass
// its read-before-write guard for a change the parent never saw.
func TestForkBashDiffDoesNotClearParentGuard(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seen := &tool.Seen{}
	parent := &Agent{Provider: &inFlight{}, Model: "m", System: "sys"}
	task := &Task{Parent: parent}
	parent.Tools = tool.NewRegistry(
		tool.ReadFile{Root: root, Seen: seen},
		tool.WriteFile{Root: root, Seen: seen},
		tool.Bash{Root: root, Seen: seen},
		task)
	ctx := context.Background()
	rf, _ := parent.Tools.Get("read_file")
	if _, err := rf.Run(ctx, json.RawMessage(`{"path":"a.txt"}`)); err != nil {
		t.Fatal(err)
	}
	fork, err := task.forkChild()
	if err != nil {
		t.Fatal(err)
	}
	fb, _ := fork.Tools.Get("bash")
	out, err := fb.Run(ctx, json.RawMessage(`{"command":"echo two > a.txt"}`))
	if err != nil || !strings.Contains(out, "this command changed files you had read") {
		t.Fatalf("fork bash: %v\n%s", err, out)
	}
	pw, _ := parent.Tools.Get("write_file")
	if _, err := pw.Run(ctx, json.RawMessage(`{"path":"a.txt","content":"parent\n"}`)); err == nil {
		t.Fatal("parent overwrote a change only the fork was shown")
	}
	// The fork was shown the diff, so it may write.
	fw, _ := fork.Tools.Get("write_file")
	if _, err := fw.Run(ctx, json.RawMessage(`{"path":"a.txt","content":"fork\n"}`)); err != nil {
		t.Fatalf("fork write refused after being shown the diff: %v", err)
	}
}

// A fork hears of no job's end, so its commands keep the hard timeout.
func TestForkBashKillsAtItsTimeout(t *testing.T) {
	parent := &Agent{Model: "m"}
	task := &Task{Parent: parent}
	parent.Tools = tool.NewRegistry(tool.Bash{Root: t.TempDir(), Jobs: &tool.Jobs{}}, task)
	fork, err := task.forkChild()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := fork.Tools.Get("bash")
	if !b.(tool.Bash).KillOnTimeout {
		t.Fatal("a fork's command may be moved to a job")
	}
	own, _ := parent.Tools.Get("bash")
	if own.(tool.Bash).KillOnTimeout {
		t.Fatal("the parent's bash changed")
	}
}
