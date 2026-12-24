package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

// /diff shows the numbers, /diff comment takes them, the drafts outlive
// the view, and /diff send starts one turn with all of them.
func TestDiffCommentsFromTheTerminal(t *testing.T) {
	h := newHarness(t, said("addressed"))
	root := h.m.opts.Cwd
	gitxtest.InitRepo(t, root)
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package a\n\nvar x = 1\n")
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "c"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	write("package a\n\nvar x = 2\n")

	h.keys("/diff a.go")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "+3  var x = 2") || !strings.Contains(v, "-   var x = 1") {
		t.Fatalf("the diff has no line numbers:\n%s", v)
	}
	h.keys("/diff comment a.go:3 why @two?")
	h.enter()
	h.keys("/clear")
	h.enter()
	h.keys("/diff send")
	h.enter()
	if !h.m.turn.running {
		t.Fatalf("no turn:\n%s", plain(h.m.View()))
	}
	h.pump(func() bool { return !h.m.turn.running })
	reqs := h.m.opts.Agent.Provider.(*scripted).reqs()
	var sent strings.Builder
	for _, msg := range reqs[0].Messages {
		sent.WriteString(msg.Text())
	}
	for _, want := range []string{"+var x = 2", "Comment: why @two?", agent.DiffRevisePrompt} {
		if !strings.Contains(sent.String(), want) {
			t.Errorf("sent lacks %q:\n%s", want, sent.String())
		}
	}
}
