package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/worktree"
)

func TestWorktreeSlashRunsAsyncAndMovesSession(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@example.com"},
		{"config", "user.name", "t"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("x\n"), 0o644)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	os.MkdirAll(filepath.Join(repo, ".janetcode"), 0o755)
	os.WriteFile(filepath.Join(repo, worktree.ProjectFile), []byte(`{"setup":["touch setup-from-worktree.marker"]}`), 0o644)

	ts := trust.Store{Path: filepath.Join(t.TempDir(), "trust.json")}
	gate := &trust.Gate{Store: ts}
	mainRoot, _, err := worktree.MainCheckout(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Set(mainRoot, trust.Full, true); err != nil {
		t.Fatal(err)
	}

	opts := fakeOptions(t)
	opts.Cwd = repo
	opts.CD = agent.NewCD(repo)
	opts.TrustGate = gate
	opts.Hooks = &HookOptions{Trust: ts}
	h := newHarnessFor(t, opts)

	cmd, done := dispatch["/worktree"](h.m, "/worktree new feat/tui-setup", []string{"/worktree", "new", "feat/tui-setup"})
	if !done || cmd == nil {
		t.Fatalf("worktree handler returned done=%v cmd=%v", done, cmd)
	}
	h.pump(func() bool { return !h.m.turn.running })

	if h.m.opts.Cwd == repo || !strings.Contains(h.m.opts.Cwd, "janetcode-worktrees") {
		t.Fatalf("session did not move into worktree: cwd=%q", h.m.opts.Cwd)
	}
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "setup-from-worktree.marker")); err != nil {
		t.Fatal("setup command did not run in worktree:", err)
	}
}
