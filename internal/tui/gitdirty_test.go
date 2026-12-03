package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// runDirty runs the command checkDirty returns and feeds its answer back.
func runDirty(t *testing.T, h *harness) {
	t.Helper()
	cmd := h.m.checkDirty()
	if cmd == nil {
		t.Fatal("checkDirty returned no command")
	}
	h.update(cmd())
}

func headerPlain(h *harness) string { return plain(h.m.headerView()) }

func TestHeaderMarksDirtyTree(t *testing.T) {
	h := newHarness(t)
	root := h.m.opts.Cwd
	gitIn(t, root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "a.txt")
	gitIn(t, root, "commit", "-q", "-m", "init")
	h.m.branch = "main"

	runDirty(t, h)
	if got := headerPlain(h); strings.Contains(got, "main*") || !strings.Contains(got, "main") {
		t.Fatalf("clean tree should show a bare branch:\n%s", got)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	runDirty(t, h)
	if got := headerPlain(h); !strings.Contains(got, "main*") {
		t.Fatalf("modified file should mark the branch dirty:\n%s", got)
	}
	// An untracked file is uncommitted work too, and committing clears it.
	gitIn(t, root, "checkout", "-q", "--", "a.txt")
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runDirty(t, h)
	if !h.m.dirty {
		t.Fatal("an untracked file should count as dirty")
	}
	gitIn(t, root, "add", "new.txt")
	gitIn(t, root, "commit", "-q", "-m", "n")
	runDirty(t, h)
	if h.m.dirty || strings.Contains(headerPlain(h), "main*") {
		t.Fatalf("a clean tree should drop the marker:\n%s", headerPlain(h))
	}
}

func TestDirtyCheckIsOffUIAndNotPerFrame(t *testing.T) {
	h := newHarness(t)
	h.m.branch = "main"
	if cmd := h.m.checkDirty(); cmd == nil {
		t.Fatal("first request should start a run")
	}
	// A second request while one is in flight starts nothing.
	if cmd := h.m.checkDirty(); cmd != nil {
		t.Fatal("a run is in flight; a second must not start")
	}
	// Rendering never asks.
	for i := 0; i < 3; i++ {
		h.m.View()
	}
	if cmd := h.m.checkDirty(); cmd != nil {
		t.Fatal("View must not clear the in-flight latch or start runs")
	}
	// The answer frees the latch.
	h.update(gitDirtyMsg{dirty: true})
	if cmd := h.m.checkDirty(); cmd == nil {
		t.Fatal("after the answer a new run should be possible")
	}
}

func TestDirtyCheckNeedsBranchAndRefreshesOnFocus(t *testing.T) {
	h := newHarness(t)
	h.m.branch = ""
	if cmd := h.m.checkDirty(); cmd != nil {
		t.Fatal("outside a git repo there is nothing to check")
	}
	h.m.branch = "main"
	_, cmd := h.m.Update(tea.FocusMsg{})
	if cmd == nil {
		t.Fatal("regaining focus should refresh the marker")
	}
}

func TestDirtyMarkerFailsQuietly(t *testing.T) {
	h := newHarness(t)
	h.m.branch = "main"
	h.m.dirty = true
	// A directory that is no git repo: git fails, the marker clears.
	h.m.opts.Cwd = t.TempDir()
	runDirty(t, h)
	if h.m.dirty {
		t.Fatal("a failed git status should not leave a stale marker")
	}
}
