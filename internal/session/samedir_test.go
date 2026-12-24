package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSameDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	for _, c := range []struct {
		recorded, cwd string
		want          bool
	}{{dir, dir, true}, {link, dir, true}, {filepath.Dir(dir), dir, false}, {"", dir, false}, {dir + "/gone", dir, false}} {
		if got := SameDir(c.recorded, c.cwd); got != c.want {
			t.Errorf("SameDir(%q, %q) = %v", c.recorded, c.cwd, got)
		}
	}
}
