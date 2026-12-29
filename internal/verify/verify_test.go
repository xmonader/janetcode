package verify

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLoadSaveAndHash(t *testing.T) {
	root := t.TempDir()
	if c, h, err := Load(root); err != nil || h != "" || len(c.Commands) != 0 {
		t.Fatalf("missing file: %+v %q %v", c, h, err)
	}
	if err := Save(root, Config{Commands: []string{"go build ./...", "go test ./..."}, Timeout: 30}); err != nil {
		t.Fatal(err)
	}
	c, h, err := Load(root)
	if err != nil || h == "" || len(c.Commands) != 2 || c.Timeout != 30 {
		t.Fatalf("Load = %+v %q %v", c, h, err)
	}
	os.WriteFile(filepath.Join(root, ProjectFile), []byte(`{"commands":["true",""]}`), 0o644)
	if _, _, err := Load(root); err == nil || !strings.Contains(err.Error(), "command 2 is empty") {
		t.Fatalf("empty command accepted: %v", err)
	}
	os.WriteFile(filepath.Join(root, ProjectFile), []byte(`{`), 0o644)
	if _, _, err := Load(root); err == nil {
		t.Fatal("bad JSON accepted")
	}
}

func TestRunStopsAtFirstFailure(t *testing.T) {
	root := t.TempDir()
	r := &Runner{Cwd: root, Config: Config{Commands: []string{"echo one > one.txt", "echo boom >&2; exit 3", "echo never > never.txt"}}}
	res := r.Run(context.Background())
	if res.OK() || res.Failed != "echo boom >&2; exit 3" || res.Exit != 3 || !strings.Contains(res.Output, "boom") {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Passed) != 1 {
		t.Fatalf("passed = %v", res.Passed)
	}
	if _, err := os.Stat(filepath.Join(root, "never.txt")); err == nil {
		t.Fatal("third command ran after a failure")
	}
	if !strings.Contains(res.Feedback(), "Exit code: 3") || !strings.Contains(res.Feedback(), "boom") {
		t.Fatalf("feedback = %q", res.Feedback())
	}
	if !strings.HasPrefix(res.Summary(), "verification failed: echo boom") {
		t.Fatalf("summary = %q", res.Summary())
	}
	if os.Getenv("JANETCODE_VERIFY") != "" {
		t.Fatal("env leaked into the test process")
	}
	// Runs keeps every command that ran, the pass's output too (signed
	// evidence hashes it); Output stays the failure's alone.
	if len(res.Runs) != 2 || res.Runs[0].Exit != 0 || res.Runs[1].Exit != 3 || !strings.Contains(res.Runs[1].Output, "boom") {
		t.Fatalf("runs = %+v", res.Runs)
	}
	pass := (&Runner{Cwd: root, Config: Config{Commands: []string{"echo hi"}}}).Run(context.Background())
	if pass.Output != "" || len(pass.Runs) != 1 || strings.TrimSpace(pass.Runs[0].Output) != "hi" {
		t.Fatalf("pass = %+v", pass)
	}
}

// A failing check's output is fed to the model, written to the session
// log and recorded by evals, exactly as a bash result is — and a bash
// result is redacted. A suite that prints the environment or a .env on
// failure must not hand over what the same command run through bash
// would not.
func TestFailureOutputIsRedacted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	key := "ghp_" + strings.Repeat("aB3d", 9)
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".env"), []byte("GITHUB_TOKEN="+key+"\n"), 0o600)
	r := &Runner{Cwd: root, Config: Config{Commands: []string{"cat .env; exit 1"}}}
	res := r.Run(context.Background())
	if res.OK() || !strings.Contains(res.Output, "GITHUB_TOKEN=") {
		t.Fatalf("res = %+v", res)
	}
	if strings.Contains(res.Output, key) || strings.Contains(res.Feedback(), key) {
		t.Fatalf("the credential reached the feedback: %q", res.Output)
	}
}

func TestRunPassAndTimeout(t *testing.T) {
	r := &Runner{Cwd: t.TempDir(), Config: Config{Commands: []string{"test \"$JANETCODE_VERIFY\" = 1", "true"}}}
	res := r.Run(context.Background())
	if !res.OK() || len(res.Passed) != 2 || !strings.HasPrefix(res.Summary(), "verified: ") {
		t.Fatalf("res = %+v", res)
	}
	r = &Runner{Cwd: t.TempDir(), Config: Config{Commands: []string{"sleep 5"}, Timeout: 1}}
	start := time.Now()
	res = r.Run(context.Background())
	if res.OK() || res.Exit != 124 || !strings.Contains(res.Output, "timed out") || time.Since(start) > 4*time.Second {
		t.Fatalf("timeout res = %+v after %s", res, time.Since(start))
	}
	var nilRunner *Runner
	if nilRunner.Enabled() || (&Runner{}).Enabled() {
		t.Fatal("empty runner reported enabled")
	}
}

// The timeout has to bound the whole process tree: a check that leaves
// something behind holding its output pipes (a dev server, a stray
// watcher) used to keep the gate — and the turn — waiting long after the
// deadline, because only the shell was killed.
func TestTimeoutKillsTheWholeTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix shell command")
	}
	r := &Runner{Cwd: t.TempDir(), Config: Config{Commands: []string{"sleep 60 & wait"}, Timeout: 1}}
	start := time.Now()
	res := r.Run(context.Background())
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("verify ran for %s despite a 1s timeout", elapsed)
	}
	if res.OK() || res.Exit != 124 {
		t.Fatalf("res = %+v", res)
	}
}

// A check's output is bounded: a runaway build must not be held in
// memory in full when only a few thousand bytes of it are ever shown.
func TestOutputIsBounded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix shell command")
	}
	r := &Runner{Cwd: t.TempDir(), Config: Config{
		Commands: []string{"head -c 4000000 /dev/zero | tr '\\0' 'x'; exit 1"},
		Timeout:  60,
	}}
	res := r.Run(context.Background())
	if res.Exit != 1 {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Output) > 2*maxEnd+1000 {
		t.Fatalf("kept %d bytes of output, cap is %d of each end", len(res.Output), maxEnd)
	}
	if !strings.Contains(res.Output, "bytes omitted") {
		t.Fatal("the truncation is not explained")
	}
}

// TestDisplayHidesTheCommand: a held-out acceptance gate runs a script
// whose path is the one thing the run must not disclose. With a Display
// entry, nothing the model or the user is shown names the command — not
// the pass list, not the failure summary, not the feedback — while the
// command itself is still what ran.
func TestDisplayHidesTheCommand(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.ToSlash(filepath.Join(dir, "held-out-9f3a2b", "gate.sh"))
	if err := os.MkdirAll(filepath.Dir(secret), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("#!/bin/sh\necho '--- FAIL: TestWidth (0.00s)'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		Config:  Config{Commands: []string{"true", secret}, Timeout: 30},
		Cwd:     dir,
		Display: map[string]string{secret: "acceptance tests"},
	}
	if got := r.CommandNames(); len(got) != 2 || got[1] != "acceptance tests" {
		t.Fatalf("CommandNames = %v", got)
	}
	res := r.Run(context.Background())
	if res.OK() {
		t.Fatal("gate passed; want a failure")
	}
	if res.Failed != "acceptance tests" {
		t.Fatalf("Failed = %q, want the label", res.Failed)
	}
	for _, s := range []string{res.Summary(), res.Feedback(), strings.Join(res.Passed, " ")} {
		if strings.Contains(s, secret) || strings.Contains(s, "held-out-9f3a2b") {
			t.Fatalf("the command path leaked into %q", s)
		}
	}
	if !strings.Contains(res.Feedback(), "TestWidth") {
		t.Fatalf("feedback lost the CI-style failure text: %q", res.Feedback())
	}
}
