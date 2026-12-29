package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/worktree"
)

func TestOpenWorktreeFlagRunsTrustedSetupAndLeavesFailureInPlace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the home directory on Windows
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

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
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, ".env"), []byte("K=V\n"), 0o600)
	os.MkdirAll(filepath.Join(repo, ".janetcode"), 0o755)
	os.WriteFile(filepath.Join(repo, worktree.ProjectFile), []byte(`{"copy":[".env"],"setup":["echo ok > setup.flag"]}`), 0o644)

	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })

	// Untrusted: --worktree still opens the session in the worktree, but
	// copies nothing and runs nothing.
	gotDir, report, err := openWorktree(&options{wtBranch: "wt-flag/untrusted"}, repo)
	if err != nil {
		t.Fatalf("untrusted openWorktree: %v", err)
	}
	_ = os.Chdir(repo) // restore before anything else runs
	report()
	if gotDir == repo {
		t.Fatal("openWorktree did not return worktree path")
	}
	if _, err := os.Stat(filepath.Join(gotDir, ".env")); !os.IsNotExist(err) {
		t.Fatal("untrusted --worktree copied .env")
	}
	if _, err := os.Stat(filepath.Join(gotDir, "setup.flag")); !os.IsNotExist(err) {
		t.Fatal("untrusted --worktree ran setup")
	}

	// Trust worktree.json in the per-file store at config.Path()'s dir.
	cfgPath, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	ts := trust.Store{Path: filepath.Join(filepath.Dir(cfgPath), "mcp-trust.json")}
	approveCurrent := func() {
		t.Helper()
		mainRoot, _, err := worktree.MainCheckout(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		_, hash, err := worktree.LoadProject(mainRoot)
		if err != nil || hash == "" {
			t.Fatalf("load worktree.json: %v", err)
		}
		if err := ts.Trust(trust.WorktreeKey(mainRoot), hash); err != nil {
			t.Fatal(err)
		}
	}
	approveCurrent()
	gotDir2, _, err := openWorktree(&options{wtBranch: "wt-flag/trusted"}, repo)
	_ = os.Chdir(repo)
	if err != nil {
		t.Fatalf("trusted openWorktree: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(gotDir2, ".env")); err != nil || string(b) != "K=V\n" {
		t.Fatalf("trusted --worktree .env = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(gotDir2, "setup.flag")); err != nil {
		t.Fatal("trusted --worktree did not run setup:", err)
	}

	// Failing setup: startup aborts with command and last output lines in
	// the error, cwd stays put, and the worktree stays on disk.
	os.WriteFile(filepath.Join(repo, worktree.ProjectFile), []byte(`{"setup":["echo setup-last-line; exit 6"]}`), 0o644)
	approveCurrent()
	before, _ := os.Getwd()
	gotDir3, _, err := openWorktree(&options{wtBranch: "wt-flag/fail"}, repo)
	after, _ := os.Getwd()
	if err == nil || !strings.Contains(err.Error(), "setup-last-line") || !strings.Contains(err.Error(), "exit code: 6") {
		t.Fatalf("failing --worktree setup err = %v", err)
	}
	if gotDir3 != repo || before != after {
		t.Fatalf("failing setup changed cwd: gotDir3=%q before=%q after=%q", gotDir3, before, after)
	}
	infos, lerr := worktree.List(context.Background(), repo)
	if lerr != nil {
		t.Fatal(lerr)
	}
	found := false
	for _, in := range infos {
		if in.Branch == "wt-flag/fail" {
			found = true
			if _, serr := os.Stat(in.Path); serr != nil {
				t.Fatalf("failed worktree directory not left in place: %v", serr)
			}
		}
	}
	if !found {
		t.Fatal("failed worktree was not left in git worktree list")
	}
}
