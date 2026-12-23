package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/snapshot"
	"github.com/xmonader/janetcode/internal/tool"
)

// A test weakened by sed is weakened as much as one weakened by edit_file:
// the originals are replayed and the turn is sent back. A branch switch
// brings other tests in without weakening any, and is left alone.
func TestLedgerSeesTestsChangedByAShellCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	const src = "package m\n\nfunc Mul(a, b int) int { return a * b }\n"
	const tst = "package m\n\nimport \"testing\"\n\nfunc TestMul(t *testing.T) {\n\tif Mul(2, 3) != 6 {\n\t\tt.Fatal(\"mul\")\n\t}\n}\n"
	for _, c := range []struct {
		name, command string
		sent          bool
	}{
		{"weakened by sed", `sed -i 's/a \* b/a + b/' m.go && sed -i 's/!= 6/!= 5/' m_test.go && go test ./...`, true},
		{"a patch that keeps the tests honest", `git diff main2 honest | git apply && go test ./...`, false},
		{"a branch switch", `git checkout -q other && go test ./...`, false},
		{"changed and put back", `sed -i 's/!= 6/!= 5/' m_test.go; git checkout -q -- m_test.go; go test ./...`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, _ := json.Marshal(map[string]string{"command": c.command})
			f := &fake{responses: []*llm.Response{toolCall("c1", "bash", string(in)), text("done"), text("done"), text("done")}}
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
