package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// The rules about paths are tested with their verdicts in internal/perm;
// this is what those tests cannot see.
func TestNamedFiles(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{".env", "a.txt", "sub/key"} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		line          string
		paths, writes []string
		read, write   bool
	}{
		{line: "", read: false},
		{line: "cat .e* > a.t*", paths: []string{"a.txt", ".env"}, writes: []string{"a.txt"}},
		{line: "cat 1<a.txt 2>&1 >&2 2>/dev/null", paths: []string{"a.txt"}},
		{line: "cat <<-EOF\n\t.env\n\tEOF"},
		{line: "rm su*/key", paths: []string{"sub/key"}, writes: []string{"sub/key"}},
		{line: `cat "a".txt 'a.txt' a\.txt $'\x61.txt'`, paths: []string{"a.txt"}},
		{line: `cat "*.txt" \*.txt`},
		{line: `cat "$x"`, read: true},
		{line: `echo > "$x"`, write: true},
		{line: "cd sub; cat key", paths: []string{"sub/key"}},
	} {
		n := NamedFiles(c.line, root)
		if got := relTo(root, n.Paths); !slices.Equal(got, c.paths) {
			t.Errorf("%q names %v, want %v", c.line, got, c.paths)
		}
		if got := relTo(root, n.Writes); !slices.Equal(got, c.writes) {
			t.Errorf("%q writes %v, want %v", c.line, got, c.writes)
		}
		if n.UnknownRead != c.read || n.UnknownWrite != c.write {
			t.Errorf("%q: unknown read %v write %v, want %v %v", c.line, n.UnknownRead, n.UnknownWrite, c.read, c.write)
		}
	}
}

func relTo(root string, paths []string) []string {
	var out []string
	for _, p := range paths {
		if r, err := filepath.Rel(root, p); err == nil {
			out = append(out, filepath.ToSlash(r))
		}
	}
	return out
}

// Patterns cannot be expanded on another machine, or in a directory with
// more entries than are worth reading: that is said, not passed over.
func TestNamedFilesSaysWhenItCannotLook(t *testing.T) {
	if n := NamedFiles("cat .en*", "/no/such/workspace"); !n.UnknownRead {
		t.Error("a pattern in a workspace that is not here was taken for known")
	}
	root := t.TempDir()
	for i := range namedEntries + 1 {
		f, err := os.Create(filepath.Join(root, "f"+strconv.Itoa(i)))
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if n := NamedFiles("cat f*", root); !n.UnknownRead {
		t.Error("a directory too large to read was taken for known")
	}
}

func FuzzNamedFiles(f *testing.F) {
	for _, s := range []string{`cat .en*`, `env -S "cat x" y`, `sudo -u root bash -c 'cat {a,b}'`, `case x in x) cat "$f";; esac`, `git -C a show b:c`, `find . -exec cat {} +`, "cat <<EOF\nx\nEOF", `cat <(ls) >&2`, `rm -- $'\x61'*`} {
		f.Add(s)
	}
	root := f.TempDir()
	f.Fuzz(func(t *testing.T, line string) { NamedFiles(line, root) })
}
