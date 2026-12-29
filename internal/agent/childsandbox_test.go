package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/tool"
)

// sandboxedProject is a session whose sandbox is on at the workspace
// profile, over a project that is not under the temp dir, which that
// profile leaves writable.
func sandboxedProject(t *testing.T) (*Agent, *Task, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap is Linux only")
	}
	sb := &shell.Sandbox{}
	if err := sb.SetBackend(shell.BackendBwrap); err != nil {
		t.Fatal(err)
	}
	if err := sb.Enable(); err != nil {
		t.Skipf("bubblewrap cannot run here: %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(wd, "outside-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for name, text := range map[string]string{
		"go.mod":    "module x\n\ngo 1.22\n",
		"x.go":      "package x\n",
		"x_test.go": "package x\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitInit(t, root)
	parent := &Agent{Model: "m", System: "sys"}
	parent.Sandbox = sb
	return parent, &Task{Parent: parent, Root: root}, root
}

// childBash is the bash of a new editing subagent, run on command.
func childBash(t *testing.T, task *Task) (*worktree, func(string) (string, error)) {
	t.Helper()
	wt, err := newWorktree(context.Background(), task.Root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wt.remove(context.Background()) })
	child, err := task.editingChild(wt, nil)
	if err != nil {
		t.Fatal(err)
	}
	bash, ok := child.Tools.Get("bash")
	if !ok {
		t.Fatal("no bash")
	}
	return wt, func(command string) (string, error) {
		in, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		return bash.Run(context.Background(), in)
	}
}

// writeOutside builds its target at run time, so only the kernel can
// refuse it.
func writeOutside(dir string) string {
	return `d=` + dir + `; f=$d/probe; echo x > "$f"`
}

func TestEditingSubagentIsUnderTheSessionSandbox(t *testing.T) {
	parent, task, root := sandboxedProject(t)
	wt, run := childBash(t, task)
	probe := filepath.Join(root, "probe")
	out, _ := run(writeOutside(root))
	if _, err := os.Stat(probe); err == nil {
		t.Fatalf("a sandboxed session's subagent wrote into the project: %s", out)
	}
	if out, err := run("echo in > inside && cat inside"); err != nil || !strings.HasPrefix(out, "in") {
		t.Fatalf("write in the checkout: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "inside")); err != nil {
		t.Fatal(err)
	}
	// What a subagent ordinarily runs still does: the tests, a build, and
	// git reading a linked worktree.
	out, err := run("go build ./... && go test -count=1 ./... && echo built; git status --short; git diff --stat HEAD; git log -1 --oneline")
	if err != nil || !strings.Contains(out, "built") || !strings.Contains(out, "?? inside") || !strings.Contains(out, "subagent base") || strings.Contains(out, "exit") {
		t.Fatalf("%q %v", out, err)
	}
	// Off and on again takes effect on a subagent already running.
	parent.Sandbox.Disable()
	if out, err := run(writeOutside(root)); err != nil {
		t.Fatalf("sandbox off: %q %v", out, err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal("with the sandbox off the write should have gone through")
	}
	if err := parent.Sandbox.Enable(); err != nil {
		t.Fatal(err)
	}
	run(writeOutside(root))
	if _, err := os.Stat(probe); err == nil {
		t.Fatal("sandbox on again did not take")
	}
}

// A fork works in the session's own tree with the session's own tools;
// read-only children are given no command to run.
func TestForksAndReadOnlyChildrenShareTheSessionSandbox(t *testing.T) {
	parent := &Agent{Model: "m", System: "sys"}
	parent.Sandbox = &shell.Sandbox{}
	parent.Tools = tool.NewRegistry(tool.Bash{Root: t.TempDir(), Sandbox: parent.Sandbox}, tool.ReadFile{Root: t.TempDir()})
	task := &Task{Parent: parent}
	fork, err := task.forkChild()
	if err != nil {
		t.Fatal(err)
	}
	tl, _ := fork.Tools.Get("bash")
	if b, ok := tl.(tool.Bash); !ok || b.Sandbox != parent.Sandbox || fork.Sandbox != parent.Sandbox {
		t.Errorf("fork: bash %#v, sandbox %p", tl, fork.Sandbox)
	}
	ro, err := task.child(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ro.Tools.Get("bash"); ok || ro.Sandbox != parent.Sandbox {
		t.Errorf("read-only child has a shell, or no sandbox: %v", ro.Sandbox)
	}
}

// With the sandbox off, the commonest mistake is still stopped: a write
// into the project by name. The file tools never could.
func TestEditingSubagentIsKeptOutOfTheProject(t *testing.T) {
	root := gitProject(t)
	task := &Task{Parent: &Agent{Model: "m", System: "sys"}, Root: root}
	wt, run := childBash(t, task)
	_, err := run("echo x > " + filepath.Join(root, "a.txt"))
	if err == nil || !strings.Contains(err.Error(), "use "+filepath.Join(wt.Dir, "a.txt")) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "alpha\n" {
		t.Fatalf("the project changed: %q", b)
	}
	if out, err := run("cat " + filepath.ToSlash(filepath.Join(root, "a.txt")) + " && echo y > a.txt"); err != nil || !strings.HasPrefix(out, "alpha") {
		t.Fatalf("%q %v", out, err)
	}
	child, err := task.editingChild(wt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(wt.Dir, "way")); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]map[string]string{
		"write_file":    {"path": filepath.Join(root, "new.txt"), "content": "x"},
		"edit_file":     {"path": filepath.Join(root, "a.txt"), "old_string": "alpha", "new_string": "x"},
		"notebook_edit": {"path": filepath.Join(root, "n.ipynb"), "source": "x", "action": "insert"},
		"read_file":     {"path": filepath.Join(root, "a.txt")},
	} {
		tl, ok := child.Tools.Get(name)
		if !ok {
			t.Fatal("no " + name)
		}
		for _, path := range []string{input["path"], filepath.Join("way", filepath.Base(input["path"]))} {
			input["path"] = path
			in, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tl.Run(context.Background(), in); err == nil || !strings.Contains(err.Error(), "outside the working directory") {
				t.Errorf("%s %s: %v", name, path, err)
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "alpha\n" {
		t.Fatalf("the project changed: %q", b)
	}
}
