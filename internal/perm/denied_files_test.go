package perm

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/shell"
)

func denyAll(t *testing.T, rules ...string) Rules {
	t.Helper()
	deny, err := ParseAll(rules)
	if err != nil {
		t.Fatal(err)
	}
	return Rules{Deny: deny}
}

func touch(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func resolved(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeniedFiles(t *testing.T) {
	root, added, elsewhere := resolved(t), resolved(t), resolved(t)
	touch(t, root, ".env", "a/b/.env", "a/key.pem", "a/ok", "keys/x/y", "real/target", "own.txt")
	touch(t, added, "deep/.env", "fine")
	touch(t, elsewhere, "deep/t.key", "deep/t.txt")
	if err := os.Symlink(filepath.Join("real", "target"), filepath.Join(root, "linked.pem")); err != nil {
		t.Skip(err)
	}
	rs := denyAll(t, "*(read:**/.env)", "bash(touches:**/*.pem)", "*(read:keys/**)", "*(read:"+filepath.ToSlash(elsewhere)+"/**/*.key)",
		"read_file(own.txt)", "*(write:own.txt)", "bash(read:own.txt, cmd:cat *)", "bash(rm *)")
	got, err := rs.DeniedFiles(root, added)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{ // by place or not
		filepath.Join(root, ".env"): false, filepath.Join(root, "a/b/.env"): false, filepath.Join(root, "a/key.pem"): false,
		filepath.Join(root, "real/target"): false, filepath.Join(root, "keys"): true,
		filepath.Join(added, "deep/.env"): false, filepath.Join(elsewhere, "deep/t.key"): true,
	}
	for _, d := range got {
		place, ok := want[d.Path]
		if !ok || place != d.ByPlace || d.Dir != (filepath.Base(d.Path) == "keys") {
			t.Errorf("unexpected %+v", d)
		}
		delete(want, d.Path)
	}
	if len(want) > 0 {
		t.Errorf("missing %v", want)
	}
}

func TestDeniedFilesNothingIsLeftOutQuietly(t *testing.T) {
	root := resolved(t)
	touch(t, root, "a", "b", "c", ".env")
	if got, err := denyAll(t, "*(read:.env)").deniedFiles(root, nil, 2); err == nil || !strings.Contains(err.Error(), "cannot all be hidden") {
		t.Errorf("past the bound: %v %v", got, err)
	}
	if got, err := denyAll(t, "bash(rm *)").deniedFiles(root, nil, 0); got != nil || err != nil {
		t.Errorf("without a rule about files nothing is looked through: %v %v", got, err)
	}
	// A rule for everything in the project leaves the project itself.
	got, err := denyAll(t, "*(read:**)").DeniedFiles(root)
	if err != nil || len(got) != 4 || slices.ContainsFunc(got, func(d shell.DeniedPath) bool { return d.Path == root }) {
		t.Errorf("%v %v", got, err)
	}
}

// Started through a link, or with a link granted, nothing was looked at.
func TestDeniedFilesBehindALinkedRoot(t *testing.T) {
	real, granted, links := resolved(t), resolved(t), resolved(t)
	touch(t, real, "sub/.env", "conf/key")
	touch(t, granted, ".env")
	if err := os.Symlink(real, filepath.Join(links, "root")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(granted, filepath.Join(links, "more")); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(links, "root")
	got, err := denyAll(t, "*(read:**/.env)", "*(read:"+filepath.ToSlash(root)+"/conf/key)").DeniedFiles(root, filepath.Join(links, "more"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, d := range got {
		paths = append(paths, d.Path)
	}
	slices.Sort(paths)
	want := []string{filepath.Join(real, "sub/.env"), filepath.Join(real, "conf/key"), filepath.Join(granted, ".env")}
	slices.Sort(want)
	if !slices.Equal(paths, want) {
		t.Errorf("got %v, want %v", paths, want)
	}
}

// A rule for everything above the project hides its neighbours, and the
// project stays a place to work in.
func TestDeniedFilesNeverHideWhereCommandsWork(t *testing.T) {
	above := resolved(t)
	touch(t, above, "p/file", "other/file")
	root := filepath.Join(above, "p")
	got, err := denyAll(t, "*(read:"+filepath.ToSlash(above)+"/**)").DeniedFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	other := false
	for _, d := range got {
		if d.Path == root || d.Path == above {
			t.Errorf("the project is hidden: %+v", d)
		}
		other = other || d.Path == filepath.Join(above, "other")
	}
	if !other {
		t.Errorf("the neighbour is not hidden: %v", got)
	}
}

func TestDeniedFilesInADirectoryThatCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs permissions that hold")
	}
	for _, mode := range []os.FileMode{0, 0o444} {
		root := resolved(t)
		touch(t, root, "d/.env")
		d := filepath.Join(root, "d")
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		got, err := denyAll(t, "*(read:**/.env)").DeniedFiles(root)
		_ = os.Chmod(d, 0o755)
		if err != nil || len(got) != 1 || got[0].Path != d || !got[0].Dir {
			t.Errorf("mode %o: %v %v", mode, got, err)
		}
	}
}
