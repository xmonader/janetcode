package localize

import (
	"context"
	"os/exec"
	"testing"
)

// A src that is itself a package is imported as src.x: put on the path, its
// logging.py replaces the standard library's and pytest cannot start.
func TestPytestLeavesASrcPackageOffThePath(t *testing.T) {
	if err := exec.Command("python3", "-c", "import pytest").Run(); err != nil {
		t.Skip("no pytest")
	}
	root := t.TempDir()
	write(t, root, "src/__init__.py", "")
	write(t, root, "src/calc.py", "def f():\n    return 1\n")
	write(t, root, "src/logging.py", "LEVEL = 1\n")
	write(t, root, "tests/test_a.py", "import sys\nsys.path.insert(0, '.')\nfrom src.calc import f\n\ndef test_f():\n    assert f() == 2\n")
	fails := Failures("FAILED tests/test_a.py::test_f - assert 1 == 2\n")
	if len(fails) != 1 {
		t.Fatalf("failures = %v", fails)
	}
	o := Pytest{}.Run(context.Background(), Tree{Root: root, Dir: root}, fails)
	if !o.Judged || !o.Failed[fails[0]] {
		t.Fatalf("judged %v, failed %v:\n%s", o.Judged, o.Failed, o.Output)
	}
}

// pytest that dies before it runs anything exits 1 like a failing test; it
// has judged nothing.
func TestPytestThatCrashesJudgesNothing(t *testing.T) {
	if err := exec.Command("python3", "-c", "import pytest").Run(); err != nil {
		t.Skip("no pytest")
	}
	root := t.TempDir()
	write(t, root, "logging.py", "LEVEL = 1\n")
	write(t, root, "test_a.py", "def test_f():\n    assert False\n")
	o := Pytest{}.Run(context.Background(), Tree{Root: root, Dir: root}, Failures("FAILED test_a.py::test_f - assert False\n"))
	if o.Judged {
		t.Fatalf("judged by a crash:\n%s", o.Output)
	}
}

// With nothing to shadow, a src that is a package still goes on the path:
// an editable install would otherwise have the rerun test the real tree.
func TestPytestPrefersTheCopyOverAnEditableInstall(t *testing.T) {
	if err := exec.Command("python3", "-c", "import pytest").Run(); err != nil {
		t.Skip("no pytest")
	}
	installed, root := t.TempDir(), t.TempDir()
	write(t, installed, "vermod.py", "V = 1\n")
	write(t, root, "src/__init__.py", "")
	write(t, root, "src/vermod.py", "V = 2\n")
	write(t, root, "test_v.py", "from vermod import V\n\ndef test_v():\n    assert V == 2\n")
	t.Setenv("PYTHONPATH", installed)
	o := Pytest{}.Run(context.Background(), Tree{Root: root, Dir: root}, Failures("FAILED test_v.py::test_v - assert 1 == 2\n"))
	if !o.Judged || len(o.Failed) != 0 {
		t.Fatalf("judged %v, failed %v:\n%s", o.Judged, o.Failed, o.Output)
	}
}
