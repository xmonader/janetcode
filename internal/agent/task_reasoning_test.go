package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/tool"
)

// Every kind of child runs under the user's reasoning ceiling and the
// thinkloop switch, not the defaults.
func TestChildrenInheritReasoningGuard(t *testing.T) {
	root := t.TempDir()
	parent := &Agent{Provider: &inFlight{}, Model: "m", System: "sys"}
	parent.ReasoningCeiling = 777_000
	parent.Off = map[string]bool{"thinkloop": true}
	task := &Task{Parent: parent}
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, task)

	ro, err := task.child(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := task.forkChild()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInit(t, root)
	wt, err := newWorktree(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer wt.remove(context.Background())
	edit, err := task.editingChild(wt, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*Agent{"read-only": ro, "fork": fork, "editing": edit} {
		if c.ReasoningCeiling != 777_000 {
			t.Errorf("%s child ceiling = %d, want the parent's 777000", name, c.ReasoningCeiling)
		}
		if !c.Off["thinkloop"] {
			t.Errorf("%s child ignores the thinkloop switch", name)
		}
	}

	parent.Off = nil
	if kid, err := task.child(nil, nil); err != nil || kid.Off["thinkloop"] {
		t.Fatalf("thinkloop switched off for a child of a parent that left it on (err=%v)", err)
	}
}
