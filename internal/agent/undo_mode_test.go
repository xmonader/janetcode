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

// Undo gives a file back its permissions with its content. A deleted
// private key used to come back readable by everyone and a deleted script
// no longer executable; git, which records only an executable bit, did
// the same to a private file the turn had merely edited.
func TestUndoGivesBackTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no permission bits")
	}
	modes := map[string]os.FileMode{"key.pem": 0o600, "run.sh": 0o755, "private.sh": 0o700, "edited.key": 0o600, "shell.key": 0o600}
	undoTurn := func(a *Agent) error {
		_, err := a.Undo(context.Background())
		return err
	}
	undoEach := func(a *Agent) error {
		for _, c := range a.Changes() {
			if _, err := a.UndoChange(c.Seq); err != nil {
				return err
			}
		}
		return nil
	}
	restoreTo := func(a *Agent) error {
		if _, err := a.PreviewUndoTurn(context.Background(), 1, false); err != nil {
			return err
		}
		_, err := a.ApplyPendingUndo(context.Background(), false)
		return err
	}
	for _, c := range []struct {
		name string
		git  bool
		undo func(*Agent) error
	}{
		{"undo in git", true, undoTurn},
		{"undo outside git", false, undoTurn},
		{"undo one change", false, undoEach},
		{"undo turn in git", true, restoreTo},
		{"undo turn outside git", false, restoreTo},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fake{responses: []*llm.Response{
				toolCall("t1", "apply_patch", `{"input":"*** Begin Patch\n*** Delete File: key.pem\n*** Delete File: run.sh\n*** Delete File: private.sh\n*** Update File: edited.key\n@@\n-one\n+two\n*** End Patch"}`),
				toolCall("t2", "bash", `{"command":"echo two >> shell.key"}`),
				text("done"),
			}}
			a, root := newAgent(t, f, nil)
			for name, mode := range modes {
				if err := os.WriteFile(filepath.Join(root, name), []byte("one\n"), mode); err != nil {
					t.Fatal(err)
				}
			}
			if c.git {
				gitInit(t, root)
				repo, err := snapshot.Open(context.Background(), root)
				if err != nil {
					t.Fatal(err)
				}
				a.Snapshots = repo
			}
			a.AutoApprove = true
			a.Tools = tool.NewRegistry(tool.ApplyPatch{Root: root}, tool.Bash{Root: root})
			if err := a.Run(context.Background(), "go", nil); err != nil {
				t.Fatal(err)
			}
			if err := c.undo(a); err != nil {
				t.Fatal(err)
			}
			for name, mode := range modes {
				p := filepath.Join(root, name)
				st, err := os.Stat(p)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if st.Mode().Perm() != mode {
					t.Errorf("%s: mode = %v, want %v", name, st.Mode().Perm(), mode)
				}
				if data, _ := os.ReadFile(p); string(data) != "one\n" && (c.git || name != "shell.key") {
					t.Errorf("%s = %q", name, data)
				}
			}
		})
	}
}
