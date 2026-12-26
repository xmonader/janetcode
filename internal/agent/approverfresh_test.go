package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What runs a script or build file changed in this session goes to the
// user; the same files unchanged, and commands that do not run them, do not.
func TestApproverGateHoldsFreshScripts(t *testing.T) {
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
