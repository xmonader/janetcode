package perm

import (
	"os"
	"path/filepath"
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
