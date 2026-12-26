package webui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/worktree"
)

func TestWebWorktreeNewRunsOffCommandAndMovesCwd(t *testing.T) {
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
	os.WriteFile(filepath.Join(repo, worktree.ProjectFile), []byte(`{"setup":["touch web-setup.marker"]}`), 0o644)

	ts := trust.Store{Path: filepath.Join(t.TempDir(), "trust.json")}
	gate := &trust.Gate{Store: ts}
	mainRoot, _, err := worktree.MainCheckout(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Set(mainRoot, trust.Full, true); err != nil {
		t.Fatal(err)
	}

	sess, err := session.New(t.TempDir(), repo, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{Provider: &scripted{}, Tools: tool.NewRegistry(), Model: "m", Log: sess, Root: repo}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newServer(ctx, Options{
		Agent: ag, Session: sess, Provider: "fake", Cwd: repo, Version: "test",
		TrustGate: gate, CD: agent.NewCD(repo),
	})
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if busy, _ := s.busyQueued(); !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	if err := s.runCommand("/worktree new feat/web-setup"); err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		busy, _ := s.busyQueued()
		cwd := s.cwd()
		if !busy && strings.Contains(cwd, "janetcode-worktrees") {
			if _, err := os.Stat(filepath.Join(cwd, "web-setup.marker")); err != nil {
				t.Fatal("web worktree setup marker missing:", err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("web /worktree new did not finish and move cwd; cwd=%q", s.cwd())
}
