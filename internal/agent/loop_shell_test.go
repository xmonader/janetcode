package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/snapshot"
	"github.com/xmonader/janetcode/internal/tool"
)

// lastWrote reports whether the loop detector counted the latest call as
// one that changed files.
func lastWrote(a *Agent) bool {
	a.loopMu.Lock()
	defer a.loopMu.Unlock()
	return len(a.loops.seq) > 0 && a.loops.seq[len(a.loops.seq)-1].wrote
}

// Outside a git repository (the qgit session) the only sign a shell
// command rewrote a file is the bash tool's note about files the agent
// had read. A patch through the shell counts as a write; a read through
// the shell does not, before or after it.
func TestShellPatchCountsAsWriteWithoutGit(t *testing.T) {
	a, root := newAgent(t, &fake{}, nil)
	a.Root = root
	p := filepath.Join(root, "view.cpp")
	if err := os.WriteFile(p, []byte("int a = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seen := &tool.Seen{}
	a.Tools = tool.NewRegistry(tool.ReadFile{Root: root, Seen: seen}, tool.Bash{Root: root, Seen: seen})
	a.AutoApprove = true
	rf, _ := a.Tools.Get("read_file")
	if _, err := rf.Run(t.Context(), []byte(`{"path":"view.cpp"}`)); err != nil {
		t.Fatal(err)
	}
	runBash(t, a, "b1", "cat view.cpp")
	if lastWrote(a) {
		t.Fatal("a cat counted as a write")
	}
	runBash(t, a, "b2", "python3 -c \"open('view.cpp','w').write('int a = 2;\\n')\"")
	if !lastWrote(a) {
		t.Fatal("a python patch of a file the agent had read did not count as a write")
	}
	runBash(t, a, "b3", "grep -n a view.cpp")
	if lastWrote(a) {
		t.Fatal("a grep after the patch counted as a write")
	}
	// Printing the tool's note is not writing a file.
	runBash(t, a, "b4", `printf '\n[this command changed files you had read:\n- view.cpp\n'`)
	if lastWrote(a) {
		t.Fatal("a command printing the changed-files note counted as a write")
	}
	// A log the agent read, appended to by something else, is polling.
	lp := filepath.Join(root, "server.log")
	if err := os.WriteFile(lp, []byte("started\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rf.Run(t.Context(), []byte(`{"path":"server.log"}`)); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		f, _ := os.OpenFile(lp, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("GET /\n")
		f.Close()
		runBash(t, a, "p"+string(rune('0'+i)), "tail -1 server.log")
		if lastWrote(a) {
			t.Fatalf("poll %d of a growing log counted as a write", i)
		}
	}
}

// In a git repository the shell audit sees every changed file, including
// one the agent never read.
func TestShellCreatedFileCountsAsWriteInGit(t *testing.T) {
	a, root := newAgent(t, &fake{}, nil)
	a.Root = root
	if err := os.WriteFile(filepath.Join(root, "README"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInit(t, root)
	repo, err := snapshot.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	a.Snapshots = repo
	a.Log = &session.Memory{}
	a.Tools = tool.NewRegistry(tool.Bash{Root: root})
	a.AutoApprove = true
	a.turnN = 1
	a.cp.beginTurn(1, len(a.Messages))
	runBash(t, a, "b1", "ls")
	if lastWrote(a) {
		t.Fatal("ls counted as a write")
	}
	runBash(t, a, "b2", "printf 'all:\\n' > Makefile")
	if !lastWrote(a) {
		t.Fatal("a file created through the shell did not count as a write")
	}
}
