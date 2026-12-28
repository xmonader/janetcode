package archtest

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	gitPackage = "github.com/xmonader/janetcode/internal/gitx"
	ownRepo    = gitPackage + "/gitxtest/ownrepo"
)

// Tests that can reach git import ownrepo, or running them from a git hook
// or `git rebase --exec` writes into the repository being worked on. What
// counts is what the test binary holds, not what the test says: a session
// started by a test takes snapshots without the test naming git.
func TestGitTestsKeepToTheirOwnRepo(t *testing.T) {
	cmd := exec.Command("go", "list", "-test", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "./...")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	builds := testsThatBuildTheProgram(t)
	reach := 0
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasSuffix(f[0], ".test") {
			continue
		}
		if !slices.Contains(f, gitPackage) && !builds[strings.TrimSuffix(f[0], ".test")] {
			continue
		}
		reach++
		if !slices.Contains(f, ownRepo) {
			t.Errorf("the tests of %s can run git: add `import _ %q` to a test file there", strings.TrimSuffix(f[0], ".test"), ownRepo)
		}
	}
	if reach < 20 {
		t.Fatalf("only %d test packages reach %s: this check no longer sees them", reach, gitPackage)
	}
}

// testsThatBuildTheProgram are the packages whose tests run a program they
// built, which reaches git without the test binary holding it.
func testsThatBuildTheProgram(t *testing.T) map[string]bool {
	found := map[string]bool{}
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "../.." && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(src), `exec.Command("go", "build"`) {
			rel, err := filepath.Rel("../..", filepath.Dir(p))
			if err != nil {
				return err
			}
			found[path.Join(module, filepath.ToSlash(rel))] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
