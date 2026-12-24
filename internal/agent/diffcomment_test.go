package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

func diffRepo(t *testing.T) (*Agent, func(name, body string), func(...string)) {
	t.Helper()
	root := t.TempDir()
	gitxtest.InitRepo(t, root)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	write("a.txt", "one\ntwo\nthree\nfour\n")
	write("gone.txt", "bye\n")
	git("add", "-A")
	git("commit", "-qm", "c")
	return &Agent{Root: root}, write, git
}

func TestDiffCommentsAreSentAsOneMessage(t *testing.T) {
	ctx := context.Background()
	a, write, git := diffRepo(t)
	write("a.txt", "one\nTWO\nthree\n")
	write("new.txt", "fresh\nlines\n")
	git("rm", "-q", "gone.txt")
	run := func(arg string) (string, string) {
		t.Helper()
		res, err := a.DiffCommand(ctx, arg, false)
		if err != nil {
			t.Fatal(err)
		}
		return res.Error, strings.Join(res.Notes, "\n") + res.Sheet
	}
	for _, bad := range []string{
		"comment a.txt:9 past the diff",
		"comment a.txt:2-1 backwards",
		"comment a.txt:2",
		"comment a.txt which line?",
		"comment ../x:1 outside",
		"send",
		"drop 1",
	} {
		if msg, _ := run(bad); msg == "" {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, good := range []string{
		"comment a.txt:2 why shout?",
		"comment a.txt:1-3 and these",
		"comment new.txt:2 untracked line",
		"comment gone.txt still needed",
		"comment a.txt:3 drop me",
		"drop 5",
	} {
		if msg, _ := run(good); msg != "" {
			t.Fatalf("%q: %s", good, msg)
		}
	}
	got := a.DiffComments()
	if len(got) != 4 || got[0].Quote != "-two\n+TWO" || got[1].Quote != " one\n-two\n+TWO\n three" || got[2].Quote != "+lines" {
		t.Fatalf("comments %+v", got)
	}
	if _, list := run("comments"); !strings.Contains(list, "2. a.txt:1-3") || strings.Contains(list, "changed since") {
		t.Fatalf("list:\n%s", list)
	}

	// The tree moves on: line 2 now holds something else.
	write("a.txt", "zero\none\nTWO\nthree\n")
	if _, list := run("comments"); !strings.Contains(list, "1. a.txt:2  (the diff changed since)") {
		t.Fatalf("list:\n%s", list)
	}
	res, err := a.DiffCommand(ctx, "send", false)
	if err != nil || res.Handover != DiffRevisePrompt {
		t.Fatalf("%+v %v", res, err)
	}
	sent := a.Messages[len(a.Messages)-1].Text()
	for _, want := range []string{"1. a.txt:2\nThe diff changed after", "-two\n+TWO", "Comment: why shout?", "3. new.txt:2\n```diff\n+lines", "4. gone.txt\nComment: still needed"} {
		if !strings.Contains(sent, want) {
			t.Errorf("sent lacks %q:\n%s", want, sent)
		}
	}
	if len(a.DiffComments()) != 0 {
		t.Fatal("comments survived being sent")
	}
}

func TestNumberDiff(t *testing.T) {
	var got []string
	for _, l := range NumberDiff("--- a/x\n+++ b/x\n@@ -1,3 +1,2 @@\n a\n--- b\n c\n@@ -9 +7,0 @@\n-z\n\\ No newline at end of file\n") {
		got = append(got, strings.TrimSpace(l.Text)+":"+string(rune('0'+l.New)))
	}
	if want := "a:1 --- b:2 c:2 -z:8"; strings.Join(got, " ") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, " "), want)
	}
}
