package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/verify"
)

// contrastProject writes files into a temporary project.
func contrastProject(t *testing.T, files map[string]string) string {
	t.Helper()
	if shell.Default().PowerShell() {
		t.Skip("the check does not run on Windows")
	}
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// contrastTurn runs one turn that writes files, then runs command.
func contrastTurn(t *testing.T, root, request string, writes [][2]string, command string, mod func(*Agent)) (*fake, *Agent, []string) {
	t.Helper()
	var rs []*llm.Response
	for i, w := range writes {
		in, _ := json.Marshal(map[string]string{"path": w[0], "content": w[1]})
		rs = append(rs, toolCall(string(rune('a'+i)), "write_file", string(in)))
	}
	in, _ := json.Marshal(map[string]string{"command": command})
	rs = append(rs, toolCall("run", "bash", string(in)), text("Done."), text("The behaviour is meant to stay."))
	f := &fake{responses: rs}
	a := &Agent{Provider: f, Model: "m", Log: &session.Memory{}, AutoApprove: true, TestContrast: true, Root: root,
		Tools: tool.NewRegistry(tool.WriteFile{Root: root}, tool.Bash{Root: root})}
	if mod != nil {
		mod(a)
	}
	var notices []string
	if err := a.Run(context.Background(), request, func(e Event) {
		if e.Kind == EvNotice || e.Kind == EvVerdict {
			notices = append(notices, e.Text)
		}
	}); err != nil {
		t.Fatal(err)
	}
	return f, a, notices
}

const (
	sumGo      = "package calc\n\nfunc Sum(a, b int) int { return a + b }\n"
	sumGoTest  = "package calc\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n"
	clampedSum = "package calc\n\nfunc Sum(a, b int) int {\n\tif a+b > 10 {\n\t\treturn 10\n\t}\n\treturn a + b\n}\n"
	// vacuous passes with and without the clamp; telling only with it.
	vacuousTest = sumGoTest + "\nfunc TestSumSmall(t *testing.T) {\n\tif Sum(2, 2) != 4 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n"
	tellingTest = sumGoTest + "\nfunc TestSumClamps(t *testing.T) {\n\tif Sum(20, 2) != 10 {\n\t\tt.Fatal(\"clamp\")\n\t}\n}\n"
)

func goContrastProject(t *testing.T) string {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	return contrastProject(t, map[string]string{"go.mod": "module calc\n\ngo 1.22\n", "calc.go": sumGo, "calc_test.go": sumGoTest})
}

func TestTestContrastReportsTestsThatPassWithoutTheChange(t *testing.T) {
	root := goContrastProject(t)
	f, a, notices := contrastTurn(t, root, "clamp the sum at 10",
		[][2]string{{"calc.go", clampedSum}, {"calc_test.go", vacuousTest}}, "go test ./...", nil)
	if len(f.requests) != 5 {
		t.Fatalf("%d model calls, want 5: one note\n%q", len(f.requests), notices)
	}
	note := diagLastText(f.requests[4])
	if !strings.Contains(note, "also pass on the code as it was before this turn") || !strings.Contains(note, "TestSumSmall") || strings.Contains(note, "TestSum,") {
		t.Fatalf("note = %q", note)
	}
	if all := strings.Join(notices, "\n"); !strings.Contains(all, " · new or changed tests also pass on the code as it was before this turn: TestSumSmall") {
		t.Errorf("no verdict carries the finding: %q", all)
	}
	if got := a.EvidenceReport().Text(); !strings.Contains(got, "note: new or changed tests also pass") {
		t.Errorf("/status = %q", got)
	}
	if o := a.Outcome(); o.Contrast == "" {
		t.Errorf("outcome = %+v", o)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "calc.go")); string(data) != clampedSum {
		t.Fatalf("the work tree changed: %q", data)
	}
}

func TestTestContrastStaysSilent(t *testing.T) {
	both := func(src, test string) [][2]string { return [][2]string{{"calc.go", src}, {"calc_test.go", test}} }
	for name, tc := range map[string]struct {
		request string
		writes  [][2]string
		command string
		mod     func(*Agent)
	}{
		"a test that fails without the change": {"clamp the sum at 10", both(clampedSum, tellingTest), "go test ./...", nil},
		"a test that does not compile without it": {"add Twice", both(sumGo+"\nfunc Twice(a int) int { return 2 * a }\n",
			sumGoTest+"\nfunc TestTwice(t *testing.T) {\n\tif Twice(2) != 4 {\n\t\tt.Fatal()\n\t}\n}\n"), "go test ./...", nil},
		"tests only":         {"check small sums", [][2]string{{"calc_test.go", vacuousTest}}, "go test ./...", nil},
		"comments in source": {"document Sum", both("package calc\n\n// Sum adds.\nfunc Sum(a, b int) int { return a + b }\n", vacuousTest), "go test ./...", nil},
		"a refactor":         {"refactor Sum", both("package calc\n\nfunc Sum(a, b int) int {\n\ts := a\n\treturn s + b\n}\n", vacuousTest), "go test ./...", nil},
		"a command not read": {"clamp the sum at 10", both(clampedSum, vacuousTest), "go vet ./... ; go test ./...", nil},
		"off":                {"clamp the sum at 10", both(clampedSum, vacuousTest), "go test ./...", func(a *Agent) { a.TestContrast = false }},
		"switched off":       {"clamp the sum at 10", both(clampedSum, vacuousTest), "go test ./...", func(a *Agent) { a.Off = map[string]bool{"testcontrast": true} }},
		"untrusted verify":   {"clamp the sum at 10", both(clampedSum, vacuousTest), "go test ./...", func(a *Agent) { a.VerifyUntrusted = true }},
	} {
		t.Run(name, func(t *testing.T) {
			f, a, notices := contrastTurn(t, goContrastProject(t), tc.request, tc.writes, tc.command, tc.mod)
			if want := len(tc.writes) + 2; len(f.requests) != want || a.Outcome().Contrast != "" {
				t.Fatalf("%d model calls, want %d; notices %q", len(f.requests), want, notices)
			}
		})
	}
}

// The verify gate's command is narrowed too, so a turn that ran nothing
// itself is still checked.
func TestTestContrastUsesTheVerifyCommand(t *testing.T) {
	root := goContrastProject(t)
	_, a, notices := contrastTurn(t, root, "clamp the sum at 10",
		[][2]string{{"calc.go", clampedSum}, {"calc_test.go", vacuousTest}}, "true", func(a *Agent) {
			a.Verify = &verify.Runner{Config: verify.Config{Commands: []string{"go build ./... && go test ./..."}}, Cwd: root}
		})
	if a.Outcome().Contrast == "" {
		t.Fatalf("notices %q", notices)
	}
}

// The copy is gone however the check ends: found, cancelled while the tests
// run, or out of its budget.
func TestTestContrastRemovesItsCopy(t *testing.T) {
	slow := "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlow(t *testing.T) {\n" +
		"\tos.MkdirAll(\"ro/sub\", 0o755)\n\tos.Chmod(\"ro\", 0o500)\n\ttime.Sleep(time.Minute)\n}\n"
	quick := strings.Replace(slow, "time.Sleep(time.Minute)", "time.Sleep(0)", 1)
	for name, tc := range map[string]struct {
		test   string
		budget time.Duration
		cancel bool
	}{
		"found":     {quick, time.Minute, false},
		"cancelled": {slow, time.Minute, true},
		"timed out": {slow, 4 * time.Second, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := goContrastProject(t)
			tmp := t.TempDir()
			for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(v, tmp)
			}
			old := contrastBudget
			contrastBudget = tc.budget
			t.Cleanup(func() { contrastBudget = old })
			write := func(id, path, body string) *llm.Response {
				in, _ := json.Marshal(map[string]string{"path": path, "content": body})
				return toolCall(id, "write_file", string(in))
			}
			f := &fake{responses: []*llm.Response{write("a", "calc.go", clampedSum), write("b", "slow_test.go", tc.test),
				toolCall("c", "bash", `{"command":"true"}`), text("Done."), text("Meant.")}}
			a := &Agent{Provider: f, Model: "m", Log: &session.Memory{}, AutoApprove: true, TestContrast: true, Root: root,
				Verify: &verify.Runner{Config: verify.Config{Commands: []string{"go test ./..."}}, Cwd: root},
				Off:    map[string]bool{"verify": true},
				Tools:  tool.NewRegistry(tool.WriteFile{Root: root}, tool.Bash{Root: root})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			copies := func() []string {
				m, _ := filepath.Glob(filepath.Join(tmp, "janetcode-contrast-*"))
				return m
			}
			seen := 0
			_ = a.Run(ctx, "clamp the sum at 10", func(e Event) {
				if e.Kind == EvNotice && strings.HasPrefix(e.Text, "test contrast: running") {
					seen = len(copies())
					if tc.cancel {
						time.AfterFunc(2*time.Second, cancel)
					}
				}
			})
			if seen != 1 {
				t.Fatalf("%d copies while running, want 1", seen)
			}
			if left := copies(); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
		})
	}
}

func TestTestContrastPytest(t *testing.T) {
	if exec.Command("python3", "-m", "pytest", "--version").Run() != nil {
		t.Skip("pytest not installed")
	}
	const old = "def total(x):\n    return x\n"
	const fixed = "def total(x):\n    return max(x, 0)\n"
	for name, tc := range map[string]struct {
		test  string
		fires bool
	}{
		"passes without": {"from calc import total\n\ndef test_total():\n    assert total(2) == 2\n", true},
		"fails without":  {"from calc import total\n\ndef test_negative():\n    assert total(-2) == 0\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			root := contrastProject(t, map[string]string{"calc.py": old})
			_, a, notices := contrastTurn(t, root, "negative totals are zero",
				[][2]string{{"calc.py", fixed}, {"test_calc.py", tc.test}}, "python3 -m pytest -q", nil)
			if got := a.Outcome().Contrast != ""; got != tc.fires {
				t.Fatalf("fired %v, want %v; notices %q", got, tc.fires, notices)
			}
		})
	}
}

func TestTestContrastNodeTest(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	const old = "exports.total = x => x;\n"
	const fixed = "exports.total = x => Math.max(x, 0);\n"
	head := "const test = require('node:test');\nconst assert = require('node:assert');\nconst { total } = require('../calc');\n"
	for name, tc := range map[string]struct {
		test  string
		fires bool
	}{
		"passes without": {head + "test('two', () => assert.equal(total(2), 2));\n", true},
		"fails without":  {head + "test('negative', () => assert.equal(total(-2), 0));\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			root := contrastProject(t, map[string]string{"calc.js": old, "package.json": `{"scripts":{"test":"node --test test/"}}`})
			_, a, notices := contrastTurn(t, root, "negative totals are zero",
				[][2]string{{"calc.js", fixed}, {"test/calc.test.js", tc.test}}, "node --test test/calc.test.js", nil)
			if got := a.Outcome().Contrast != ""; got != tc.fires {
				t.Fatalf("fired %v, want %v; notices %q", got, tc.fires, notices)
			}
		})
	}
}

// The reruns are local processes, so a remote workspace has none.
func TestTestContrastStaysOffARemoteWorkspace(t *testing.T) {
	root := goContrastProject(t)
	ws := tool.NewLocal(root)
	ws.Set(fakeRemote{root: "/srv/app"})
	f, _, notices := contrastTurn(t, root, "clamp the sum at 10",
		[][2]string{{"calc.go", clampedSum}, {"calc_test.go", vacuousTest}}, "go test ./...", func(a *Agent) { a.Workspace = ws })
	if len(f.requests) != 4 || strings.Contains(strings.Join(notices, "\n"), "test contrast") {
		t.Fatalf("%d model calls: %q", len(f.requests), notices)
	}
}
