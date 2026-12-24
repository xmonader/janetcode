package aiwatch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

type repo struct {
	t    *testing.T
	root string
	n    int
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	r := &repo{t: t, root: t.TempDir()}
	gitxtest.InitRepo(t, r.root)
	return r
}

func (r *repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.root
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %s", args, out)
	}
}

// write saves a file the way an editor does, with a time of its own.
func (r *repo) write(name, body string) {
	r.t.Helper()
	p := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.n++
	at := time.Now().Add(time.Duration(r.n) * time.Second)
	if err := os.Chtimes(p, at, at); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-qm", "c")
}

func (r *repo) watch() *Watcher {
	r.t.Helper()
	w, err := New(r.root)
	if err != nil {
		r.t.Fatal(err)
	}
	return w
}

func lines(cs []Comment) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Path+":"+c.Text[len(c.Text)-1])
	}
	return strings.Join(out, " | ")
}

func requests(t *testing.T, w *Watcher, want string) {
	t.Helper()
	if got := lines(w.Poll().Requests); got != want {
		t.Fatalf("requests = %q, want %q", got, want)
	}
}

func TestOnlyNewOrChangedComments(t *testing.T) {
	r := newRepo(t)
	r.write("committed.go", "// old AI!\n")
	r.commit()
	r.write("dirty.go", "// older AI!\n")
	w := r.watch()
	requests(t, w, "")

	// Editing around a comment that was there does not send it.
	r.write("committed.go", "// old AI!\nvar x int\n")
	r.write("dirty.go", "// older AI!\nvar y int\n")
	requests(t, w, "")

	r.write("committed.go", "// old AI!\nvar x int // new AI!\n")
	requests(t, w, "committed.go:// new AI!")
	requests(t, w, "")
	// Saved again, unchanged.
	r.write("committed.go", "// old AI!\nvar x int // new AI!\n")
	requests(t, w, "")
	// Changed, and in an untracked file.
	r.write("dirty.go", "// older, and then some AI!\n")
	r.write("sub/new.py", "# why? AI?\n")
	requests(t, w, "dirty.go:// older, and then some AI! | sub/new.py:# why? AI?")
	// Removed and written again is new again.
	r.write("sub/new.py", "x = 1\n")
	requests(t, w, "")
	r.write("sub/new.py", "# why? AI?\n")
	requests(t, w, "sub/new.py:# why? AI?")
}

func TestContextWaitsForARequest(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit()
	w := r.watch()
	r.write("b.go", "// this is the retry loop AI\n")
	r.write("gone.go", "// forget me AI\n")
	res := w.Poll()
	if len(res.Requests)+len(res.Context) != 0 {
		t.Fatalf("context alone sent: %+v", res)
	}
	r.write("gone.go", "x\n")
	r.write("a.go", "package a\n// now bound it AI!\n")
	res = w.Poll()
	if lines(res.Requests) != "a.go:// now bound it AI!" || lines(res.Context) != "b.go:// this is the retry loop AI" {
		t.Fatalf("got %+v", res)
	}
	msg := Message(res)
	for _, want := range []string{"a.go:2 (AI!)", "b.go:1 (context)", "remove that comment"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "no edits") {
		t.Errorf("no question was asked:\n%s", msg)
	}
	if q := Message(Result{Requests: []Comment{{Path: "a.py", Line: 1, Mark: '?', Text: []string{"# why AI?"}}}}); !strings.Contains(q, "make no edits") || strings.Contains(q, "remove") {
		t.Errorf("question message:\n%s", q)
	}
}

func TestIgnoredProseAndOutsideFilesAreNotRead(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "build/\n")
	r.write(".janetcodeignore", "private/\n")
	r.commit()
	outside := filepath.Join(t.TempDir(), "o.go")
	if err := os.WriteFile(outside, []byte("// out AI!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := r.watch()
	r.write("build/gen.go", "// ignored AI!\n")
	r.write("private/p.go", "// excluded AI!\n")
	r.write("NOTES.md", "// prose AI!\n")
	r.write("big.go", "// big AI!\n"+strings.Repeat("x", maxFile))
	if err := os.Symlink(outside, filepath.Join(r.root, "link.go")); err != nil {
		t.Skip(err)
	}
	requests(t, w, "")
}

func TestOnlyTheWatchedDirectory(t *testing.T) {
	r := newRepo(t)
	r.write("sub/a.go", "package a\n")
	r.commit()
	w, err := New(filepath.Join(r.root, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	r.write("outside.go", "// no AI!\n")
	r.write("sub/a.go", "package a // yes AI!\n")
	requests(t, w, "a.go:// yes AI!")
}

func TestGitMovesAreNotRequests(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit()
	r.git("branch", "other")
	r.write("a.go", "package a\n// committed on main AI!\n")
	r.commit()
	r.git("checkout", "-q", "other")
	w := r.watch()

	r.git("checkout", "-q", "-")
	requests(t, w, "")

	r.write("a.go", "package a\n// stash me AI!\n")
	requests(t, w, "a.go:// stash me AI!")
	r.git("stash")
	requests(t, w, "")
	r.git("stash", "pop", "-q")
	requests(t, w, "")

	// A comment removed and then restored from the commit.
	r.git("checkout", "-q", "a.go")
	requests(t, w, "")
	r.write("a.go", "package a\n")
	requests(t, w, "")
	r.git("checkout", "-q", "a.go")
	requests(t, w, "")
}

func TestManyFilesAtOnceAreNotRequests(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit()
	w := r.watch()
	for i := range bulk + 1 {
		r.write(filepath.Join("gen", string(rune('a'+i))+".go"), "// do AI!\n")
	}
	res := w.Poll()
	if len(res.Requests) != 0 || !strings.Contains(res.Note, "files changed at once") {
		t.Fatalf("got %+v", res)
	}
	requests(t, w, "")
}

func TestAgentWritesAreNotRequests(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit()
	w := r.watch()

	done := w.AgentCall([]byte(`{"path":"b.go","content":"// from the agent AI!\n"}`))
	r.write("b.go", "// from the agent AI!\n")
	// Saved by the user while that call runs.
	r.write("a.go", "package a // from the user AI!\n")
	requests(t, w, "a.go:// from the user AI!")
	done()
	requests(t, w, "")

	// The text an edit takes away is not text the agent writes.
	done = w.AgentCall([]byte(`{"old_string":"// AI!","new_string":"x"}`))
	done()
	r.write("c.go", "// AI!\n")
	requests(t, w, "c.go:// AI!")

	// And once a call is long over, the user may write the same words.
	w.Poll()
	r.write("d.go", "// from the agent AI!\n")
	requests(t, w, "d.go:// from the agent AI!")
}

func TestRebaseline(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit()
	w := r.watch()
	r.write("b.go", "// restored by undo AI!\n")
	w.Rebaseline()
	requests(t, w, "")
}

func TestNeedsGit(t *testing.T) {
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	if _, err := New(t.TempDir()); err == nil {
		t.Fatal("watched a directory outside git")
	}
}
