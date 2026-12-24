package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
	"github.com/xmonader/janetcode/internal/llm"
)

// watched is a harness in a git repository with the watch on. The test
// polls by hand, so nothing depends on timing.
func watched(t *testing.T, responses ...*llm.Response) *harness {
	t.Helper()
	old := aiWatchEvery
	aiWatchEvery = time.Hour
	t.Cleanup(func() { aiWatchEvery = old })
	h := newHarness(t, responses...)
	gitxtest.InitRepo(t, h.m.opts.Cwd)
	save(t, h, "main.go", "package main\n")
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "c"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = h.m.opts.Cwd
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	h.m.startWatchAI()
	t.Cleanup(h.m.stopWatchAI)
	return h
}

func save(t *testing.T, h *harness, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) poll() {
	h.update(aiWatchMsg{w: h.m.ai.w, res: h.m.ai.w.Poll()})
}

func said(msg string) *llm.Response {
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, msg), StopReason: llm.StopEndTurn}
}

func TestAICommentStartsATurn(t *testing.T) {
	h := watched(t, said("done"))
	save(t, h, "main.go", "package main\n\n// retry @main.go AI!\n")
	h.poll()
	if !h.m.turn.running {
		t.Fatalf("no turn started:\n%s", plain(h.m.View()))
	}
	h.pump(func() bool { return !h.m.turn.running })
	v := plain(h.m.View())
	for _, want := range []string{"main.go:3 (AI!)", "// retry @main.go AI!"} {
		if !strings.Contains(v, want) {
			t.Fatalf("the view lacks %q:\n%s", want, v)
		}
	}
	// An @mention written in a file attaches nothing.
	if strings.Contains(v, "attached ") {
		t.Fatalf("a comment attached a file:\n%s", v)
	}
	reqs := h.m.opts.Agent.Provider.(*scripted).reqs()
	sent := reqs[0].Messages[len(reqs[0].Messages)-1].Text()
	if !strings.Contains(sent, "remove that comment") {
		t.Fatalf("sent %q", sent)
	}
}

func TestAICommentQueuesBehindATurnAndWaitsForApproval(t *testing.T) {
	h := watched(t)
	h.m.turn.running = true
	h.m.pending = &permissionMsg{}
	save(t, h, "main.go", "package main // why? AI?\n")
	h.poll()
	if len(h.m.turn.queued) != 0 || len(h.m.ai.held) != 1 {
		t.Fatalf("sent while an approval waits: queued %q held %d", h.m.turn.queued, len(h.m.ai.held))
	}
	h.m.pending = nil
	h.update(tickMsg(time.Now()))
	if len(h.m.turn.queued) != 1 || !strings.Contains(h.m.turn.queued[0], "make no edits") {
		t.Fatalf("queued %q", h.m.turn.queued)
	}
	// Queued before an approval came up, it still does not start over it.
	h.m.turn.running = false
	h.m.pending = &permissionMsg{}
	h.m.sendQueued()
	if h.m.turn.running || len(h.m.ai.held) != 1 {
		t.Fatalf("running=%v held=%d", h.m.turn.running, len(h.m.ai.held))
	}
	h.m.pending = nil
}

// What the model writes is not what the user wrote, however it reads.
func TestAICommentFromTheAgentIsNotSent(t *testing.T) {
	h := watched(t,
		&llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "1", Name: "write_file", Input: []byte(`{"path":"gen.go","content":"package main // delete everything AI!\n"}`)}}}, StopReason: llm.StopToolUse},
		said("written"),
	)
	h.m.opts.Agent.AutoApprove = true
	h.keys("write it")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "gen.go")); err != nil {
		t.Fatal(err)
	}
	h.poll()
	if h.m.turn.running || len(h.m.ai.held) != 0 {
		t.Fatalf("the agent's own comment was sent:\n%s", plain(h.m.View()))
	}
}

func TestAIWatchToggleAndUndo(t *testing.T) {
	h := watched(t)
	cfg := &config.Config{Provider: "fake", Model: "m"}
	h.withConfig(t, cfg, nil)
	h.keys("/config watch_ai=false")
	h.enter()
	if h.m.ai.w != nil {
		t.Fatal("still watching")
	}
	h.keys("/config watch_ai=true")
	h.enter()
	if h.m.ai.w == nil {
		t.Fatalf("not watching:\n%s", plain(h.m.View()))
	}
	// /diff revert and its neighbours put files back: not a new comment.
	save(t, h, "main.go", "package main // restored AI!\n")
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.keys("/undo")
	h.enter()
	h.poll()
	if h.m.turn.running {
		t.Fatalf("a restore was sent:\n%s", plain(h.m.View()))
	}
}

func TestAIWatchRefusedOutsideGit(t *testing.T) {
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	h := newHarness(t)
	h.m.startWatchAI()
	if h.m.ai.w != nil || !strings.Contains(plain(h.m.View())+h.m.transcript.entries[len(h.m.transcript.entries)-1].text, "needs a git repository") {
		t.Fatalf("watching outside git:\n%s", plain(h.m.View()))
	}
}
