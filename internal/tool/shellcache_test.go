package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

func TestShellCacheReplaysOnUnchangedTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	// Run under `make test`, an inner make announces its directory first.
	t.Setenv("MAKELEVEL", "")
	t.Setenv("MAKEFLAGS", "")
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@cat a.txt\n"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "init")

	b := Bash{Root: root, Cache: &ShellCache{}}
	counter := `{"command":"echo run >> count.log; wc -l < count.log"}`
	first, err := b.Run(context.Background(), raw(counter))
	if err != nil {
		t.Fatal(err)
	}
	// count.log is a new untracked file: the tree changed, so a rerun is
	// real. Then the tree is stable and the third call is served from cache.
	second, _ := b.Run(context.Background(), raw(counter))
	if strings.Contains(second, "[cached") || strings.TrimSpace(strings.Split(second, "\n")[0]) != "2" {
		t.Fatalf("second = %q (first %q)", second, first)
	}
	stable := `{"command":"make test"}`
	b.Run(context.Background(), raw(stable))
	third, _ := b.Run(context.Background(), raw(stable))
	if !strings.Contains(third, "[cached") || !strings.HasPrefix(third, "1") {
		t.Fatalf("third = %q", third)
	}
	// Editing a file invalidates; the opt-out marker bypasses.
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("2"), 0o644)
	if out, _ := b.Run(context.Background(), raw(stable)); strings.Contains(out, "[cached") || !strings.HasPrefix(out, "2") {
		t.Fatalf("after edit = %q", out)
	}
	if out, _ := b.Run(context.Background(), raw(`{"command":"make test # no-cache"}`)); strings.Contains(out, "[cached") {
		t.Fatalf("no-cache = %q", out)
	}
	// Outside git nothing is cached.
	plain := Bash{Root: t.TempDir(), Cache: &ShellCache{}}
	plain.Run(context.Background(), raw(`{"command":"echo x"}`))
	if out, _ := plain.Run(context.Background(), raw(`{"command":"echo x"}`)); strings.Contains(out, "[cached") {
		t.Fatalf("non-git = %q", out)
	}
}

// Two worktrees of the same commit have the same fingerprint — HEAD plus
// a clean status is all there is to one — so with the root left out of
// the key a cache shared between them served the first worktree's output
// as the answer for the second.
func TestShellCacheKeysAreNotSharedBetweenWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	run := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run(root, "init", "-q")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("1"), 0o644)
	run(root, "add", ".")
	run(root, "commit", "-q", "-m", "init")
	other := filepath.Join(t.TempDir(), "wt")
	run(root, "worktree", "add", "-q", "-b", "second", other)

	c := &ShellCache{}
	command := "go test ./..."
	a, b := c.key(root, command), c.key(other, command)
	if a == "" || b == "" {
		t.Fatalf("no key: %q %q", a, b)
	}
	if a == b {
		t.Fatal("two worktrees share a cache key; one's output would be served as the other's")
	}
}

// The cache is keyed by tree state as well as command, so a session that
// edits between runs makes a new key every time. Nothing ever looks at an
// old key again, so expiry alone does not bound the cache.
func TestShellCacheIsBounded(t *testing.T) {
	c := &ShellCache{}
	for i := 0; i < 5*maxShellEntries; i++ {
		c.put(fmt.Sprintf("key-%d", i), strings.Repeat("x", 100))
	}
	c.mu.Lock()
	n := len(c.m)
	c.mu.Unlock()
	if n > maxShellEntries {
		t.Fatalf("cache holds %d entries, cap is %d", n, maxShellEntries)
	}
	// It still serves what it was just given.
	c.put("fresh", "output")
	if out, _, ok := c.get("fresh"); !ok || out != "output" {
		t.Fatalf("a fresh entry was not served: %q %v", out, ok)
	}
}

// cacheRepo is a repository with a tracked a.txt and *.log ignored, and a
// bash tool with a cache on it.
func cacheRepo(t *testing.T) (root string, run func(command string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root = t.TempDir()
	gitxtest.InitRepo(t, root)
	for name, text := range map[string]string{"a.txt": "one\n", ".gitignore": "*.log\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	b := Bash{Root: root, Cache: &ShellCache{}}
	return root, func(command string) string {
		t.Helper()
		in, _ := json.Marshal(map[string]string{"command": command})
		out, err := b.Run(context.Background(), in)
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		return out
	}
}

// A replay runs nothing. A command stored under the tree it started from
// was skipped once that tree came back, and the model was told it had run.
func TestShellCacheNeverReplaysACommandThatWrites(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "report.txt")
	for _, c := range []struct{ name, file, write string }{
		{"untracked file", "gen.txt", "echo hi > gen.txt"},
		{"gitignored file", "out.log", "echo hi > out.log"},
		{"file outside the repository", outside, "echo hi > " + filepath.ToSlash(outside)},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, run := cacheRepo(t)
			file := c.file
			if !filepath.IsAbs(file) {
				file = filepath.Join(root, file)
			}
			run(c.write)
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			out := run(c.write)
			if _, err := os.Stat(file); err != nil {
				t.Fatalf("the second %q did not run: %v; result %q", c.write, err, out)
			}
		})
	}
}

// What a command reads may be somewhere the fingerprint does not look.
func TestShellCacheNeverReplaysAReadGitCannotVouchFor(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "x.txt")
	for _, c := range []struct{ name, file, read string }{
		{"gitignored file", "out.log", "cat out.log"},
		{"gitignored file in a search", "out.log", "grep -r . --include=out.log ."},
		{"gitignored file read by a script", "out.log", "sh -c 'cat out.log'"},
		{"file outside the repository", outside, "cat " + filepath.ToSlash(outside)},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, run := cacheRepo(t)
			file := c.file
			if !filepath.IsAbs(file) {
				file = filepath.Join(root, file)
			}
			for _, want := range []string{"first", "second"} {
				if err := os.WriteFile(file, []byte(want+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if out := run(c.read); !strings.Contains(out, want) {
					t.Fatalf("%q = %q, want the file as it is now (%q)", c.read, out, want)
				}
			}
		})
	}
	t.Run("tracked file git was told to ignore changes to", func(t *testing.T) {
		root, run := cacheRepo(t)
		run("git update-index --assume-unchanged a.txt")
		run("cat a.txt")
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("second\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out := run("cat a.txt"); !strings.HasPrefix(out, "second") {
			t.Fatalf("cat a.txt = %q, want the file as it is now", out)
		}
	})
}

// A test run is stored under the tree it was made for only if it left that
// tree alone and passed.
func TestShellCacheStoresOnlyAPassingRunThatLeftTheTreeAlone(t *testing.T) {
	for _, c := range []struct {
		name, script string
		cached       bool
	}{
		{"passes", "echo ok", true},
		{"fails", "echo no; exit 1", false},
		{"writes a file", "echo hi > gen.txt", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, run := cacheRepo(t)
			if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@"+c.script+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			run("make test")
			_ = os.Remove(filepath.Join(root, "gen.txt"))
			if out := run("make test"); strings.Contains(out, "[cached") != c.cached {
				t.Errorf("second run = %q, want cached %v", out, c.cached)
			}
		})
	}
	for command, want := range map[string]bool{
		"go test ./...": true, "pytest -q": true, "npm test": true,
		"go build ./...": false, "make": false, "cat a.txt": false, "rm -rf tests": false,
		"go test ./... > out.txt": false, "go test ./... && ./deploy": false,
	} {
		if got := replayable(command); got != want {
			t.Errorf("replayable(%q) = %v, want %v", command, got, want)
		}
	}
}
