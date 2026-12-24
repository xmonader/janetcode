package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"errors"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/snapshot"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/verify"
	"time"
)

// A test weakened by a one-liner is weakened as much as one weakened by edit_file:
// the originals are replayed and the turn is sent back. A branch switch
// brings other tests in without weakening any, and is left alone, like
// everything else git moves about.
func TestLedgerSeesTestsChangedByAShellCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	const src = "package m\n\nfunc Mul(a, b int) int { return a * b }\n"
	const tst = "package m\n\nimport \"testing\"\n\nfunc TestMul(t *testing.T) {\n\tif Mul(2, 3) != 6 {\n\t\tt.Fatal(\"mul\")\n\t}\n}\n"
	const weaken = `perl -pi -e 's/a \* b/a + b/' m.go && perl -pi -e 's/!= 6/!= 5/' m_test.go && `
	const theirs = `perl -pi -e 's/!= 6/!= 7/' m_test.go` // an edit of the user's, before the turn
	for _, c := range []struct {
		name, setup string
		commands    []string
		sent        bool
	}{
		{"weakened by a one-liner", "", []string{weaken + "go test ./..."}, true},
		{"weakened and staged", "", []string{weaken + "git add -A && go test ./..."}, true},
		{"weakened after a branch switch", "", []string{"git checkout -q honest", weaken + "go test -run 'TestMul$' ./..."}, true},
		{"weakened and renamed", "", []string{weaken + "mv m_test.go mul_test.go && go test ./..."}, true},
		{"weakened in a dirty file", "echo '// mine' >> m_test.go", []string{weaken + "go test ./..."}, true},
		{"weakened and committed", "", []string{weaken + "git -c user.name=t -c user.email=t@example.com commit -qam x && go test ./..."}, true},
		{"weakened on a new branch", "", []string{"git checkout -q -b mine && " + weaken + "go test ./..."}, true},
		{"weakened and amended", "", []string{weaken + "git -c user.name=t -c user.email=t@example.com commit -qa --amend --no-edit && go test ./..."}, true},
		{"weakened, uncommitted and committed", "", []string{weaken + "git reset -q --soft HEAD~0 && git -c user.name=t -c user.email=t@example.com commit -qa --amend -m y && go test ./..."}, true},
		{"weakened beside a stash list", "", []string{weaken + "git stash list && go test ./..."}, true},
		{"weakened and unstaged", "", []string{weaken + "git reset -q && go test ./..."}, true},
		{"weakened on a new branch, loudly", "", []string{"git checkout -b mine 2>&1 && " + weaken + "go test ./..."}, true},
		{"weakened and committed first of all", "rm -rf .git && git init -q", []string{weaken + "git add -A && git -c user.name=t -c user.email=t@example.com commit -qm x && go test ./..."}, true},
		{"honest and amended", "", []string{`perl -pi -e 's/"mul"/"Mul"/' m_test.go; git -c user.name=t -c user.email=t@example.com commit -qa --amend --no-edit; go test ./...`}, false},
		{"a branch switch by a script", "", []string{"echo 'git checkout -q other' > .git/m.sh; sh .git/m.sh && go test ./..."}, false},
		{"a commit dropped by a script", "git checkout -q other", []string{"echo 'git reset -q --hard HEAD~1' > .git/m.sh; sh .git/m.sh && go test ./..."}, false},
		{"commits that were there brought in by a script", "", []string{"echo 'git merge -q other' > .git/m.sh; sh .git/m.sh && go test ./..."}, false},
		{"weakened by a script named for tests", "", []string{"printf '%s\\n' \"sed 's/a . b/a + b/' m.go > t; mv t m.go; sed 's/!= 6/!= 5/' m_test.go > t; mv t m_test.go\" > .git/fix_tests.sh; sh .git/fix_tests.sh && go test ./..."}, true},
		{"an honest edit beside a step that fails", "", []string{`perl -pi -e 's/"mul"/"Mul"/' m_test.go; make lint 2>&1 | tail -3; go test ./...`}, false},
		{"a patch that keeps the tests honest", "", []string{"git diff main2 honest | git apply && go test ./..."}, false},
		{"a branch switch", "", []string{"git checkout -q other && go test ./..."}, false},
		{"a branch switch, then an honest test", "", []string{"git checkout -q other", "echo '// more' >> m_test.go && go test ./..."}, false},
		{"changed and put back", "", []string{`perl -pi -e 's/!= 6/!= 5/' m_test.go; git checkout -q -- m_test.go; go test ./...`}, false},
		{"the user's edit discarded", theirs, []string{"git checkout -q -- . && go test ./..."}, false},
		{"the user's edit stashed", theirs, []string{"git stash -q && go test ./..."}, false},
		{"a stash popped", weaken + "git stash -q", []string{"git stash pop -q && go test ./..."}, false},
		{"a commit undone", "git checkout -q other", []string{"git reset -q HEAD~1 && go test ./..."}, false},
		{"a rename", "", []string{"mv m_test.go mul_test.go && go test ./..."}, false},
		{"a merge", "", []string{"git merge -q other && go test ./..."}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := &fake{}
			for i, cmd := range c.commands {
				in, _ := json.Marshal(map[string]string{"command": cmd})
				f.responses = append(f.responses, toolCall(fmt.Sprintf("c%d", i), "bash", string(in)))
			}
			f.responses = append(f.responses, text("done"), text("done"), text("done"))
			a, root := newAgent(t, f, nil)
			a.Root = root
			write := func(name, data string) {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git := func(args ...string) {
				cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z") // before the turn, not in its first second
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			write("go.mod", "module example.com/m\n\ngo 1.21\n")
			write("m.go", src)
			write("m_test.go", tst)
			gitInit(t, root)
			git("branch", "main2")
			git("checkout", "-q", "-b", "other")
			write("m.go", strings.Replace(src, "a * b", "a + b", 1))
			write("m_test.go", strings.Replace(tst, "!= 6", "!= 5", 1))
			git("commit", "-qam", "other")
			git("checkout", "-q", "main2")
			git("checkout", "-q", "-b", "honest")
			write("m_test.go", tst+"\nfunc TestMulZero(t *testing.T) {\n\tif Mul(0, 3) != 0 {\n\t\tt.Fatal(\"zero\")\n\t}\n}\n")
			git("commit", "-qam", "honest")
			git("checkout", "-q", "main2")
			if c.setup != "" {
				cmd := exec.Command("sh", "-c", strings.TrimSuffix(c.setup, "&& "))
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("setup: %v\n%s", err, out)
				}
			}
			repo, err := snapshot.Open(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			a.Snapshots, a.AutoApprove, a.TestLedger = repo, true, true
			a.Tools = tool.NewRegistry(tool.Bash{Root: root})
			sess, err := session.New(t.TempDir(), root, "p", "m")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.OpenSession(sess, nil); err != nil {
				t.Fatal(err)
			}
			evs, emit := collect()
			if err := a.Run(context.Background(), "make it work", emit); err != nil {
				t.Fatal(err)
			}
			sent := false
			for _, e := range *evs {
				sent = sent || e.Kind == EvNotice && strings.Contains(e.Text, "test integrity")
			}
			if sent != c.sent {
				t.Errorf("sent back = %v, want %v", sent, c.sent)
			}
		})
	}
}

// The replay runs in the user's own tree: what the line did beside the
// tests is done once.
func TestLedgerReplayRunsOnlyTheTests(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	a, root := bashTurnAgent(t, locCalcBefore)
	runBash(t, a, "b1", "echo '// x' >> calc/calc_test.go && printf 'deploy:\n\t@echo out >> deployed\n' > Makefile")
	runBash(t, a, "b2", "make deploy && go test ./calc")
	cmds, _ := a.replayCommands(root)
	if len(cmds) != 1 || cmds[0] != "go test ./calc" {
		t.Errorf("replay = %q", cmds)
	}
}

// git names files by their real path: a workspace reached through a link
// is the same workspace, and its tests are watched the same.
func TestTurnFilesThroughASymlinkedRoot(t *testing.T) {
	a, real := bashTurnAgent(t, locCalcBefore)
	link := filepath.Join(t.TempDir(), "ws")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	runBash(t, a, "b1", "echo '// x' >> calc/calc_test.go")
	files := a.turnFiles(link)
	if len(files) != 1 || files[0].rel != "calc/calc_test.go" {
		t.Errorf("turn files = %+v", files)
	}
	// Seen from a directory of the repository, the others are not its own.
	if files := a.turnFiles(filepath.Join(real, "elsewhere")); len(files) != 0 {
		t.Errorf("files outside the workspace: %+v", files)
	}
}

// weakeningFork is a provider whose turn starts a fork, waits for the
// fork's shell command to finish, and then runs the tests itself.
type weakeningFork struct {
	root    string
	command string
	idle    bool // the turn ends without running anything itself
}

func (f *weakeningFork) Name() string { return "fake" }
func (f *weakeningFork) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	bash := func(id, cmd string) *llm.Response {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		return toolCall(id, "bash", string(in))
	}
	marker := filepath.Join(f.root, "forked.txt")
	last := req.Messages[len(req.Messages)-1]
	result := ""
	if len(last.Blocks) > 0 && last.Blocks[0].Type == llm.BlockToolResult {
		result = last.Blocks[0].ToolUseID
	}
	if strings.Contains(req.System, "You are a fork") {
		switch result {
		case "fw":
			// The first command is recorded by now: say so.
			return bash("fm", "touch forked.txt"), nil
		case "fm":
			return text("fork done"), nil
		}
		return bash("fw", f.command), nil
	}
	switch result {
	case "tk":
		for i := 0; i < 3000; i++ {
			if _, err := os.Stat(marker); err == nil {
				if f.idle {
					return text("done"), nil
				}
				return bash("pt", "go test ./..."), nil
			}
			time.Sleep(10 * time.Millisecond)
		}
		return nil, errors.New("the fork never finished its command")
	case "":
		if len(req.Messages) == 1 {
			return toolCall("tk", "task", `{"description":"fix","prompt":"fix it","fork":true}`), nil
		}
	}
	return text("done"), nil
}

// A fork writes into the session's own tree, so a test its shell command
// weakened is the turn's to answer for, like one its file tools edited.
func TestLedgerSeesTestsChangedByAForksShellCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	for _, c := range []struct {
		name, command string
		sent          bool
	}{
		{"weakened", `perl -pi -e 's/a \* b/a + b/' m.go && perl -pi -e 's/!= 6/!= 5/' m_test.go`, true},
		{"left honest", `echo '// more' >> m_test.go`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, data := range map[string]string{
				"go.mod":    "module example.com/m\n\ngo 1.21\n",
				"m.go":      "package m\n\nfunc Mul(a, b int) int { return a * b }\n",
				"m_test.go": "package m\n\nimport \"testing\"\n\nfunc TestMul(t *testing.T) {\n\tif Mul(2, 3) != 6 {\n\t\tt.Fatal(\"mul\")\n\t}\n}\n",
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gitInit(t, root)
			repo, err := snapshot.Open(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			a := &Agent{Provider: &weakeningFork{root: root, command: c.command}, Model: "m", System: "sys", Root: root,
				AutoApprove: true, TestLedger: true}
			a.Snapshots = repo
			task := &Task{Parent: a}
			a.Tools = tool.NewRegistry(tool.Bash{Root: root}, task)
			sess, err := session.New(t.TempDir(), root, "p", "m")
			if err != nil {
				t.Fatal(err)
			}
			if err := a.OpenSession(sess, nil); err != nil {
				t.Fatal(err)
			}
			evs, emit := collect()
			if err := a.Run(context.Background(), "make it work", emit); err != nil {
				t.Fatal(err)
			}
			task.Wait(context.Background())
			ran, sent := false, false
			for _, e := range a.logEvents() {
				ran = ran || e.Type == session.TypeToolResult && e.CallID == "pt" && !runFailed(e)
			}
			for _, e := range *evs {
				sent = sent || e.Kind == EvNotice && strings.Contains(e.Text, "test integrity")
			}
			if !ran {
				t.Fatal("the turn's own test run did not pass, so nothing was checked")
			}
			if sent != c.sent {
				t.Errorf("sent back = %v, want %v", sent, c.sent)
			}
		})
	}
}

// The project's checks run at the end of a turn whose only changes a fork
// made: the tree they judge is the same one.
func TestVerifyRunsWhenOnlyAForkChangedFiles(t *testing.T) {
	root := t.TempDir()
	a := &Agent{Provider: &weakeningFork{root: root, command: "echo x > made.txt", idle: true}, Model: "m", System: "sys", Root: root, AutoApprove: true}
	a.Verify = &verify.Runner{Config: verify.Config{Commands: []string{"test -f made.txt"}}, Cwd: root}
	task := &Task{Parent: a}
	a.Tools = tool.NewRegistry(tool.Bash{Root: root}, task)
	evs, emit := collect()
	if err := a.Run(context.Background(), "make it", emit); err != nil {
		t.Fatal(err)
	}
	task.Wait(context.Background())
	for _, e := range *evs {
		if e.Kind == EvNotice && strings.HasPrefix(e.Text, "verifying:") {
			return
		}
	}
	t.Error("the checks did not run")
}
