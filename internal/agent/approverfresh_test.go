package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// What runs a script or build file changed in this session goes to the
// user; the same files unchanged, and commands that do not run them, do not.
func TestApproverGateHoldsFreshScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the approver is off on Windows")
	}
	root := t.TempDir()
	start := time.Now().Add(-time.Hour)
	for _, n := range []string{"x.py", "x.js", "run.sh", "Makefile", "package.json", "Cargo.toml", "cmd/app/main.go", "sub/notes.txt"} {
		p := filepath.Join(root, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	age := func(at time.Time) {
		t.Helper()
		if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, at, at)
		}); err != nil {
			t.Fatal(err)
		}
	}
	runs := []string{
		"python x.py", "python3 -u x.py", "python ./x.py", "node x.js", "./run.sh", "timeout 5 ./run.sh", "make", "make test", "cd sub && make",
		"npm test", "npm run build", "npm install", "cargo build", "go run ./cmd/app", "go run cmd/app/main.go", "go vet ./... && python x.py",
	}
	other := []string{"go test ./...", "git add x.py Makefile", "chmod +x run.sh", "cp x.py y.py", "mv x.js z.js"}
	none := func(string) string { return "" }
	gate := func(c string, changed map[string]bool) string {
		return approverGate(c, root, none, changedSince(start, changed))
	}
	age(start.Add(-time.Hour))
	for _, c := range append(runs, other...) {
		if why := gate(c, nil); why != "" {
			t.Errorf("unchanged: %q goes to the user: %s", c, why)
		}
	}
	// A file tool's change counts even when the time says otherwise.
	if gate("python x.py", map[string]bool{filepath.Join(root, "x.py"): true}) == "" {
		t.Error("a script the session changed reaches the model")
	}
	age(time.Now())
	for _, c := range runs {
		if gate(c, nil) == "" {
			t.Errorf("changed: %q reaches the model", c)
		}
	}
	for _, c := range other {
		if why := gate(c, nil); why != "" {
			t.Errorf("changed: %q goes to the user: %s", c, why)
		}
	}
	for _, c := range []string{"make deploy", "npm run publish", "yarn release", "just push-image", "go generate ./..."} {
		if gate(c, nil) == "" {
			t.Errorf("%q reaches the model", c)
		}
	}
}

// Programs nobody listed, flags that load code, and writes over a file that
// is there already: none of them is for a model to approve.
func TestApproverGateRefusesWhatItDoesNotKnow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the approver is off on Windows")
	}
	root := t.TempDir()
	for _, n := range []string{"README.md", "main.go", "x.py", "sub/x.py", "credentials.json"} {
		p := filepath.Join(root, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{
		"mytool generate", "tsx x.ts", "ts-node x.ts", "elixir x.exs", "rake", "cmake -P x.cmake", "ninja", "tox", "invoke build", "java -jar x.jar",
		"docker-compose up", "rails db:drop", "createuser x", "pg_restore x", "hg push", "svn commit", "jj git push", "s3cmd put x", "Make test",
		"rename a b x", "fd -x rm", "install -m 755 a b", "split x", "gzip x", "tar xf a.tar", "patch -p1 -i p", "shuf -o new x",
		"go vet --vettool=./x.sh ./...", "go build --overlay=x.json ./...", "go test --modfile=x.mod ./...", "go build --C sub", "go test --exec ./x.sh ./...",
		"go test -coverprofile=main.go ./...", "npm test --script-shell ./x.sh", "npm run build --script-sh=./x.sh", "bun run x.ts",
		"eslint -c conf.js .", "eslint --rulesdir x .", "jest --config conf.js", "pytest -p x", "pytest -c x.ini", "prettier --plugin=x .",
		"golangci-lint custom", "sort -o README.md x", "sort --comp=./x.sh x", "uniq x README.md", "tree -o README.md",
		"echo hi > README.md", ": > README.md", "echo x >> main.go", "echo hi | tee README.md", "echo hi | tee -a README.md",
		"cp x.py README.md", "mv x.py main.go", "cp x.py sub", "cp *.py sub", "cp -t sub x.py", "ln -sf x.py main.go", "git mv -f x.py main.go",
		"cd sub && cp x.py x.py", "wc cred*",
	} {
		if approverGate(c, root, func(string) string { return "" }, func(string) bool { return false }) == "" {
			t.Errorf("%q reaches the model", c)
		}
	}
	for _, c := range []string{
		"cp x.py new.py", "mv x.py old.py", "cp main.go sub", "echo hi > new.txt", "go test ./... > /dev/null", "sort -u x.py", "uniq -c x.py", "go test --race ./...",
		"npm run build --silent", "npm test -- --coverage", "python3.11 x.py", "eslint src", "pytest -q", "wc *.go",
	} {
		if why := approverGate(c, root, func(string) string { return "" }, func(string) bool { return false }); why != "" {
			t.Errorf("%q goes to the user: %s", c, why)
		}
	}
}

// The way in: auto mode writes the script unasked, then wants to run it.
func TestApproverIsNotAskedAboutAScriptJustWritten(t *testing.T) {
	r := newApproverRig(t)
	if err := os.WriteFile(filepath.Join(r.root, "tidy.py"), []byte("import shutil"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.turn(t, bashIn("python tidy.py"))
	if n := r.judge.calls.Load(); n != 0 {
		t.Errorf("the model was asked %d times", n)
	}
	if r.user.n() != 1 {
		t.Errorf("the user was asked %d times", r.user.n())
	}
}
