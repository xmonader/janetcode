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

// mktemp and mv leave a file 0600. The undo gives a file that was public
// its old mode, and one that was private stays so, even when the turn
// deleted it.
func TestUndoRestoresWhoCouldReadAFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix file modes")
	}
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "bash", `{"command":"t=$(mktemp ./tmp.XXXXXX) && echo two > $t && mv $t pub.txt && rm key.txt"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, nil)
	modes := map[string]os.FileMode{"pub.txt": 0o644, "key.txt": 0o600}
	for name, mode := range modes {
		if err := os.WriteFile(filepath.Join(root, name), []byte("one\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	gitInit(t, root)
	repo, err := snapshot.Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	a.Snapshots = repo
	a.AutoApprove = true
	a.Tools = tool.NewRegistry(tool.Bash{Root: root})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, mode := range modes {
		st, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm() & 0o044; got != mode&0o044 {
			t.Errorf("%s is %v after the undo, was %v", name, st.Mode().Perm(), mode)
		}
	}
}
