package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/snapshot"
	"github.com/xmonader/janetcode/internal/tool"
)

// An undo that needed a second try is one undo: one redo brings the whole
// turn back, with git's snapshots and without.
func TestOneRedoAfterARetriedUndo(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a directory this user cannot write")
	}
	for _, git := range []bool{false, true} {
		f := &fake{responses: []*llm.Response{
			toolCall("t1", "write_file", `{"path":"sub/f.txt","content":"turn\n"}`),
			toolCall("t2", "write_file", `{"path":"a.txt","content":"turn\n"}`),
			text("done"),
		}}
		a, root := newAgent(t, f, nil)
		sub := filepath.Join(root, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		files := []string{filepath.Join(sub, "f.txt"), filepath.Join(root, "a.txt")}
		for _, p := range files {
			if err := os.WriteFile(p, []byte("before\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if git {
			gitInit(t, root)
			repo, err := snapshot.Open(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			a.Snapshots = repo
		}
		a.AutoApprove = true
		a.Tools = tool.NewRegistry(tool.WriteFile{Root: root})
		if err := a.Run(context.Background(), "go", nil); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(sub, 0o555); err != nil {
			t.Fatal(err)
		}
		_, err := a.Undo(context.Background())
		_ = os.Chmod(sub, 0o755)
		if err == nil {
			t.Fatal("the undo could not write sub/f.txt, and says nothing")
		}
		expect := func(step, want string) {
			t.Helper()
			for _, p := range files {
				if got, _ := os.ReadFile(p); string(got) != want {
					t.Errorf("git=%v, %s: %s = %q, want %q", git, step, filepath.Base(p), got, want)
				}
			}
		}
		if _, err := a.Undo(context.Background()); err != nil {
			t.Fatal(err)
		}
		expect("undo", "before\n")
		if _, err := a.Redo(context.Background()); err != nil {
			t.Fatal(err)
		}
		expect("redo", "turn\n")
		if _, err := a.Undo(context.Background()); err != nil {
			t.Fatal(err)
		}
		expect("undo again", "before\n")
	}
}
