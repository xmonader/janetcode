package perm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A rule for a directory that is a system link (/etc on macOS, /bin on a
// merged-/usr Linux) covers the files in it. A link anywhere below, which
// the model could have made, widens nothing.
func TestAllowRuleThroughATopLevelLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the links are those of a Unix system")
	}
	covered := false
	for _, dir := range []string{"/etc", "/bin", "/lib"} {
		fi, err := os.Lstat(dir)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		covered = true
		if !pathsMatch(dir+"/*", []string{dir + "/janetcode-no-such-file"}, "", modeAll) {
			t.Errorf("%s/* does not cover a file in %s", dir, dir)
		}
	}
	if !covered {
		t.Log("no top-level directory here is a link")
	}
	root := t.TempDir()
	if err := os.Symlink("/usr", filepath.Join(root, "sub")); err != nil {
		t.Skip(err)
	}
	if pathsMatch(filepath.Join(root, "sub")+"/*", []string{filepath.Join(root, "sub", "bin")}, root, modeAll) {
		t.Error("a link in the workspace widened a rule to where it points")
	}
}
