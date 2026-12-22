package tree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestScratchHoldsUncommittedChangesUnderTheProjectPrefix(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	top := t.TempDir()
	root := filepath.Join(top, "sub")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", top}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, cleanup, err := Scratch(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a.txt": "edited\n", "new.txt": "new\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s in the scratch copy: %q %v", name, got, err)
		}
	}
	// What a rerun writes there never reaches the real tree.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("subset\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "edited\n" {
		t.Fatalf("the real tree changed: %q", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the scratch copy outlived cleanup: %v", err)
	}
}

// A project in no repository gets a copy too, without what it ignores.
func TestScratchCopiesADirectoryInNoRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	for name, body := range map[string]string{"a.txt": "a\n", ".gitignore": "/.venv\n", ".venv/x": "x\n", "sub/b.txt": "b\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir, cleanup, err := Scratch(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s in the copy: %q %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".venv")); !os.IsNotExist(err) {
		t.Errorf("the ignored directory was copied: %v", err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the copy outlived cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		t.Errorf("the project gained a .git: %v", err)
	}
}
