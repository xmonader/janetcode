//go:build !windows

package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A file only its group could read came back from a restore readable by
// everybody.
func TestRestoreKeepsAFileFromOthers(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o640, 0o660} {
		for name, change := range map[string]func(p string) error{
			"deleted": os.Remove,
			"replaced by a 0600 file": func(p string) error {
				if err := os.Remove(p); err != nil {
					return err
				}
				return os.WriteFile(p, []byte("b\n"), 0o600)
			},
		} {
			dir := t.TempDir()
			if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v %s", err, out)
			}
			p := filepath.Join(dir, "secret.env")
			if err := os.WriteFile(p, []byte("a\n"), mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
			r, err := Open(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			s, err := r.Take(context.Background(), "x")
			if err != nil {
				t.Fatal(err)
			}
			if err := change(p); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Restore(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if got := st.Mode().Perm(); got != mode {
				t.Errorf("%v file, %s: %v after the restore", mode, name, got)
			}
		}
	}
}
