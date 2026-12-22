package gitship

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The repository's hooks see the environment git gave them, not ours: with
// GIT_LITERAL_PATHSPECS in it a hook's own '*.go' matched nothing.
func TestAPreCommitHookCanUsePatterns(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	c := exec.Command("sh", "-c", `git init -q && git config user.name a && git config user.email a@b && echo x > r && git add r && git commit -qm i
cat > .git/hooks/pre-commit <<'H'
#!/bin/sh
if git diff --cached --name-only -- '*.go' | grep -q .; then echo "lint: bad.go is not formatted"; exit 1; fi
H
chmod +x .git/hooks/pre-commit`)
	c.Dir = root
	if o, err := c.CombinedOutput(); err != nil {
		t.Fatal(string(o))
	}
	if err := os.WriteFile(filepath.Join(root, "bad.go"), []byte("package  x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, err := Commit(context.Background(), root, []string{"bad.go"}, "add bad.go")
	if err == nil {
		t.Errorf("the pre-commit hook refuses this commit, and it went through as %s", sha)
	}
}
