package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/snapshot"
	"github.com/xmonader/janetcode/internal/tool"
)

// lockDir makes dir read-only until the returned func runs, and skips the
// test where that does not stop a write (root).
func lockDir(t *testing.T, dir string) (unlock func()) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	unlock = func() { os.Chmod(dir, 0o755) }
	t.Cleanup(unlock)
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("a read-only directory does not stop this user")
	}
	return unlock
}

// An undo that git could not finish used to drop the checkpoint and its
// snapshot, which held the only copy of the user's uncommitted work: the
// retry said there was nothing to undo. It also named the file it had
// failed on as restored.
func TestFailedUndoKeepsTheCheckpointForARetry(t *testing.T) {
	for _, git := range []bool{true, false} {
		name := "file copies"
		if git {
			name = "git"
		}
		t.Run(name, func(t *testing.T) {
			f := &fake{responses: []*llm.Response{
				toolCall("t1", "write_file", `{"path":"sub/f.txt","content":"turn\n"}`),
				toolCall("t2", "write_file", `{"path":"a.txt","content":"turn\n"}`),
				text("done"),
			}}
			a, root := newAgent(t, f, nil)
			sub := filepath.Join(root, "sub")
			p := filepath.Join(sub, "f.txt")
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			os.WriteFile(p, []byte("committed\n"), 0o644)
			if git {
				gitInit(t, root)
				repo, err := snapshot.Open(context.Background(), root)
				if err != nil {
					t.Fatal(err)
				}
				a.Snapshots = repo
			}
			os.WriteFile(p, []byte("uncommitted work\n"), 0o644)
			a.AutoApprove = true
			a.Tools = tool.NewRegistry(tool.WriteFile{Root: root})
			if err := a.Run(context.Background(), "go", nil); err != nil {
				t.Fatal(err)
			}
			unlock := lockDir(t, sub)
			done, err := a.Undo(context.Background())
			if err == nil {
				t.Fatal("undo could not write sub/f.txt, so it should report an error")
			}
			joined := strings.Join(done, "\n")
			if strings.Contains(joined, "restored "+p) || !strings.Contains(joined, "restored "+filepath.Join(root, "a.txt")) {
				t.Fatalf("done = %q; want a.txt restored and sub/f.txt not claimed", done)
			}
			if n := len(a.Checkpoints()); n != 1 {
				t.Fatalf("%d checkpoints after the failed undo, want 1", n)
			}
			unlock()
			done, err = a.Undo(context.Background())
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			if strings.Contains(strings.Join(done, "\n"), "left ") {
				t.Fatalf("the retry took its own first half for someone else's edit: %q", done)
			}
			if data, _ := os.ReadFile(p); string(data) != "uncommitted work\n" {
				t.Fatalf("sub/f.txt = %q after the retry", data)
			}
			if _, err := a.Undo(context.Background()); !errors.Is(err, ErrNothingToUndo) {
				t.Fatalf("a finished undo should use up the checkpoint: %v", err)
			}
		})
	}
}

// Redo has the same way to fail, and what it fails on is the turn's work.
func TestFailedRedoCanBeRunAgain(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"sub/f.txt","content":"turn\n"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, nil)
	sub := filepath.Join(root, "sub")
	p := filepath.Join(sub, "f.txt")
	os.Mkdir(sub, 0o755)
	os.WriteFile(p, []byte("before\n"), 0o644)
	a.AutoApprove = true
	a.Tools = tool.NewRegistry(tool.WriteFile{Root: root})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(context.Background()); err != nil {
		t.Fatal(err)
	}
	unlock := lockDir(t, sub)
	if _, err := a.Redo(context.Background()); err == nil {
		t.Fatal("redo could not write sub/f.txt, so it should report an error")
	}
	unlock()
	if _, err := a.Redo(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if data, _ := os.ReadFile(p); string(data) != "turn\n" {
		t.Fatalf("sub/f.txt = %q after the redo", data)
	}
}
