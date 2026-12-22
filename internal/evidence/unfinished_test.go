package evidence

import "testing"

const goRed = "ok  \tex/a\t0.002s\n--- FAIL: TestB (0.00s)\n    b_test.go:3: broken\nFAIL\nFAIL\tex/b\t0.002s\nFAIL\n"

// A line can go on after its check and exit 0 whatever the check did.
func TestMaskedFailureReadsTheRunnersOwnReport(t *testing.T) {
	for _, c := range []struct {
		name, cmd, out string
		want           bool
	}{
		{"go, echo after", `go test ./...; echo "exit: $?"`, goRed + "exit: 1", true},
		{"go, or true", "go test ./... || true", goRed, true},
		{"go, next line", "cd x\ngo test ./...\necho done", goRed + "done", true},
		{"pytest", "pytest || true", "=== 2 failed, 3 passed in 0.12s ===", true},
		{"pytest -q", "pytest -q; echo done", "2 failed, 3 passed in 0.12s\ndone", true},
		{"pytest errors", "pytest; true", "=== 3 passed, 1 error in 0.12s ===", true},
		{"cargo", "cargo test; true", "test result: FAILED. 3 passed; 1 failed; 0 ignored", true},
		{"unittest", "python3 -m unittest; true", "Ran 4 tests in 0.1s\n\nFAILED (failures=1)", true},
		{"jest", "npx jest || true", "Tests:       1 failed, 4 passed, 5 total", true},
		{"mocha", "npx mocha || true", "  4 passing (10ms)\n  1 failing\n", true},

		{"green go", "go test ./...; echo done", "ok  \tex/a\t0.002s\ndone", false},
		{"0 failed, cargo", "cargo test; echo done", "test result: ok. 3 passed; 0 failed; 0 ignored", false},
		{"0 failed, plain", "make test; echo done", "12 passed, 0 failed in 0.3s\ndone", false},
		{"0 failed, jest", "npx jest; echo done", "Tests:       0 failed, 5 passed, 5 total", false},
		{"xfailed", "pytest; echo done", "=== 5 passed, 2 xfailed in 0.10s ===", false},
		{"a test named for failure", "pytest -v; echo done", "t.py::test_failed_login PASSED\n=== 1 passed in 0.10s ===", false},
		{"a log line about failure", "go test -v ./...; echo done", "2026/01/01 login failed: 3 failed attempts in 10s\n--- PASS: TestLogin (0.00s)\nok  \tex/a\t0.002s", false},
		{"the word in prose", "npm test; echo done", "retries requests that FAILED once\nError: 1 failed (expected)\n3 passing", false},

		{"the check's own exit", "go test -v ./...", goRed, false},
		{"and-chained", "go test -v ./... && echo done", goRed, false},
		{"cd first", "cd x; go test -v ./...", goRed, false},
		{"trailing semicolon", "go test -v ./...;", goRed, false},
	} {
		if got := MaskedFailure(c.cmd, c.out); got != c.want {
			t.Errorf("%s: MaskedFailure(%q, %q) = %v, want %v", c.name, c.cmd, c.out, got, c.want)
		}
	}
}

func TestUnfinishedKnowsEveryWayACommandIsCutShort(t *testing.T) {
	for out, want := range map[string]bool{
		"Started background job 1 (pid 5): go test ./...":                                            true,
		"Started interactive job 1 (pid 5) on a terminal: go test ./...\nIt printed:\nok  \ta\t0.1s": true,
		"Still running after 3m0s, so it was moved to background job 1":                              true,
		"Moved to the background as job 1 (pid 5): go test ./...":                                    true,
		"The command is waiting for input. It asked:\nok  \ta\t0.1s\nContinue?":                      true,
		"ok  \ta\t0.1s\n\n[command timed out after 2m0s and was killed]":                             true,
		"[inline check stopped: it printed nothing for 45s (process group killed). ...]":             true,
		"ok  \ta\t0.1s": false,
		"ok  \ta\t0.1s\nTestTimeout: the command timed out after 2s and was killed, as it should": false,
		"[command timed out after 1s and was killed]\n--- FAIL: TestX (0.00s)\n\n[exit code 1]":   false,
	} {
		if got := Unfinished(out) != ""; got != want {
			t.Errorf("Unfinished(%q) = %v, want %v", out, got, want)
		}
	}
}

// A line that shows the tests red without the fix and green with it ends
// on the same check's own exit code.
func TestMaskedFailureLetsTheLastRunSpeak(t *testing.T) {
	const out = "--- FAIL: TestX (0.00s)\nFAIL\nFAIL\tx\t0.002s\nok  \tx\t0.002s\n"
	for cmd, want := range map[string]bool{
		"git stash; go test ./...; git stash pop; go test ./...":    false,
		"go test ./...; sed -i s/1/2/ a.go && go test ./...":        false,
		"go test ./...; sed -i s/1/2/ a.go; go test ./...; echo ok": true,
		"go test ./a; go test ./b":                                  true,
		"cd a; go test ./...; cd ../b; go test ./...":               true,
		"go test ./... || true":                                     true,
	} {
		if got := MaskedFailure(cmd, out); got != want {
			t.Errorf("MaskedFailure(%q) = %v, want %v", cmd, got, want)
		}
	}
}
