package localize

import (
	"context"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPytestFailuresReadsTheSummary(t *testing.T) {
	out := "tests/test_a.py .F.E [100%]\n\n=== short test summary info ===\r\n" +
		"FAILED tests/test_a.py::test_mul - assert 5 == 6\r\n" +
		"FAILED tests/test_a.py::TestX::test_p[a b - c] - ValueError: x - y\n" +
		"FAILED tests/test_a.py::test_mul - assert 5 == 6\n" +
		"ERROR tests/test_a.py::test_fixture\n" +
		"ERROR tests/test_broken.py - ImportError: no module\n" +
		"FAILED (failures=1)\n"
	want := []Test{
		{"tests/test_a.py", "test_mul"},
		{"tests/test_a.py", "TestX::test_p[a b - c]"},
		{"tests/test_a.py", "test_fixture"},
	}
	if got := (Pytest{}).Failures(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := (Pytest{}).Failures("--- FAIL: TestX (0.00s)\nFAIL\tm/x\t0.1s\n"); got != nil {
		t.Fatalf("go test output read as pytest: %+v", got)
	}
}

const (
	pyGap    = "\n\n# one\n# two\n# three\n# four\n# five\n# six\n# seven\n\n\n"
	pyBefore = "def add(a, b):\n    return a + b\n" + pyGap + "def mul(a, b):\n    return a * b\n" + pyGap + "def neg(a):\n    return -a\n" + pyGap + "LAST = 1\n"
	pyTests  = "from calc import add, mul, neg\n\n\ndef test_add():\n    assert add(1, 2) == 3\n\n\ndef test_mul():\n    assert mul(2, 3) == 6\n\n\ndef test_neg():\n    assert neg(4) == -4\n"
)

func pyRepo(t *testing.T) string {
	t.Helper()
	if exec.Command("python3", "-m", "pytest", "--version").Run() != nil {
		t.Skip("pytest not installed")
	}
	root := t.TempDir()
	write(t, root, "pyproject.toml", "[tool.pytest.ini_options]\naddopts = \"-x\"\n")
	write(t, root, "src/calc/__init__.py", pyBefore)
	write(t, root, "tests/test_calc.py", pyTests)
	return root
}

func pyTest(t *testing.T, root string) string {
	t.Helper()
	cmd := exec.Command("python3", "-m", "pytest", "-q", "--maxfail=0")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "PYTHONPATH="+filepath.Join(root, "src"))
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// The broken hunk keeps the file's size, so a bytecode cache would run one
// subset's code for another's.
func TestRunFindsThePythonHunkThatBrokeTheTest(t *testing.T) {
	root := pyRepo(t)
	after := strings.Replace(pyBefore, "a * b", "a + b", 1)
	after = strings.Replace(after, "    return a + b\n", "    # sum\n    return a + b\n", 1)
	after = strings.Replace(after, "return -a", "return 0 - a", 1)
	write(t, root, "src/calc/__init__.py", after)
	out := pyTest(t, root)
	edits := []Edit{{Path: "src/calc/__init__.py", Existed: true, Before: []byte(pyBefore), Exists: true, After: []byte(after)}}
	rep := Run(context.Background(), Request{Root: root, Edits: edits, Output: out, Budget: 2 * time.Minute, Scratch: copyScratch})
	if rep.Skipped != "" {
		t.Fatalf("skipped: %s\n%s", rep.Skipped, out)
	}
	if rep.Lang != "pytest" || len(rep.Units) != 3 || !reflect.DeepEqual(rep.Minimal, []int{1}) || !rep.Complete || !rep.OthersPass {
		t.Fatalf("report: %s units=%d minimal=%v complete=%v othersPass=%v", rep.Lang, len(rep.Units), rep.Minimal, rep.Complete, rep.OthersPass)
	}
	if len(rep.Suspects) == 0 || rep.Suspects[0].Name != "mul" || rep.Suspects[0].Score != 1 || !rep.Suspects[0].Edited {
		t.Fatalf("suspects: %+v", rep.Suspects)
	}
}

// A test the turn wrote is absent from what the turn found: that is not a
// failure the turn inherited, and not a reason to give up.
func TestRunPythonTestWrittenThisTurn(t *testing.T) {
	root := pyRepo(t)
	after := strings.Replace(pyBefore, "return -a", "return 0 - a", 1) + "\n\ndef sub(a, b):\n    return b - a\n"
	tests := "from calc import sub\n\n\ndef test_sub():\n    assert sub(3, 1) == 2\n"
	oldTests := strings.Replace(pyTests, "neg\n", "neg, sub\n", 1) + "\n\ndef test_sub_again():\n    assert sub(3, 1) == 2\n"
	write(t, root, "src/calc/__init__.py", after)
	write(t, root, "tests/test_sub.py", tests)
	write(t, root, "tests/test_calc.py", oldTests)
	out := pyTest(t, root)
	edits := []Edit{
		{Path: "src/calc/__init__.py", Existed: true, Before: []byte(pyBefore), Exists: true, After: []byte(after)},
		{Path: "tests/test_sub.py", Exists: true, After: []byte(tests)},
		{Path: "tests/test_calc.py", Existed: true, Before: []byte(pyTests), Exists: true, After: []byte(oldTests)},
	}
	rep := Run(context.Background(), Request{Root: root, Edits: edits, Output: out, Budget: 2 * time.Minute, Scratch: copyScratch})
	if rep.Skipped != "" || len(rep.Tests) != 2 {
		t.Fatalf("skipped %q, tests %v\n%s", rep.Skipped, rep.Tests, out)
	}
	hit := false
	for _, m := range rep.Minimal {
		if strings.Contains(strings.Join(rep.Units[m].Hunk.Lines, ""), "return 0 - a") {
			t.Errorf("the harmless hunk is blamed: %v", rep.Minimal)
		}
		hit = hit || strings.Contains(strings.Join(rep.Units[m].Hunk.Lines, ""), "return b - a")
	}
	if !hit {
		t.Errorf("the hunk holding sub is not named: %v of %d", rep.Minimal, len(rep.Units))
	}
}
