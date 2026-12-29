package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/xmonader/janetcode/internal/textfmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func TestReadFileWindow(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o644)
	r := ReadFile{Root: root}
	out, err := r.Run(context.Background(), raw(`{"path":"a.txt","offset":2,"limit":2}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "2\ttwo\n3\tthree\n... (1 more lines)\n"
	if out != want {
		t.Fatalf("got %q want %q", out, want)
	}
	if _, err := r.Run(context.Background(), raw(`{"path":"missing.txt"}`)); err == nil {
		t.Fatal("expected error for missing file")
	}
	if _, err := r.Run(context.Background(), raw(`{"path":"a.txt","bogus":1}`)); err == nil {
		t.Fatal("expected error for unknown field")
	}
	os.WriteFile(filepath.Join(root, "bin"), []byte("ab\x00cd"), 0o644)
	if _, err := r.Run(context.Background(), raw(`{"path":"bin"}`)); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("expected binary error, got %v", err)
	}
}

func TestExtraDirAllowsRead(t *testing.T) {
	root := t.TempDir()
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(extra, "x.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := NewLocal(root)
	if err := ws.AddDir(extra); err != nil {
		t.Fatal(err)
	}
	r := ReadFile{Root: root, WS: ws}
	out, err := r.Run(context.Background(), raw(`{"path":`+mustJSON(filepath.Join(extra, "x.txt"))+`}`))
	if err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("extra read: %v %q", err, out)
	}
	if _, err := r.Run(context.Background(), raw(`{"path":"/etc/passwd"}`)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("outside extra: %v", err)
	}
	bare := ReadFile{Root: root}
	if _, err := bare.Run(context.Background(), raw(`{"path":`+mustJSON(filepath.Join(extra, "x.txt"))+`}`)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("no extra dirs: %v", err)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestPathEscapeRejected(t *testing.T) {
	root := t.TempDir()
	r := ReadFile{Root: root}
	for _, p := range []string{"../etc/passwd", "/etc/passwd", "a/../../x"} {
		if _, err := r.Run(context.Background(), raw(`{"path":"`+p+`"}`)); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%s: expected outside-root error, got %v", p, err)
		}
	}
	// Symlink pointing outside root.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644)
	os.Symlink(outside, filepath.Join(root, "link"))
	if _, err := r.Run(context.Background(), raw(`{"path":"link/secret"}`)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("symlink: expected outside-root error, got %v", err)
	}
}

func TestWriteAndEdit(t *testing.T) {
	root := t.TempDir()
	w := WriteFile{Root: root}
	out, err := w.Run(context.Background(), raw(`{"path":"sub/dir/f.go","content":"package x\n\nfunc A() {}\nfunc B() {}\n"}`))
	if err != nil || out != "Created sub/dir/f.go (4 lines)" {
		t.Fatalf("write: %v %q", err, out)
	}
	e := EditFile{Root: root}
	if _, err := e.Run(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"func Z","new_string":"func Y"}`)); err == nil {
		t.Fatal("expected not-found error")
	}
	if _, err := e.Run(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"func ","new_string":"func "}`)); err == nil {
		t.Fatal("expected identical error")
	}
	if _, err := e.Run(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"func ","new_string":"fn "}`)); err == nil || !strings.Contains(err.Error(), "2 times") {
		t.Fatalf("expected ambiguity error, got %v", err)
	}
	prev, err := e.Preview(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"func A","new_string":"func Alpha"}`))
	if err != nil || !strings.Contains(prev, "-func A() {}\n+func Alpha() {}\n") {
		t.Fatalf("preview: %v\n%s", err, prev)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "sub/dir/f.go")); strings.Contains(string(got), "Alpha") {
		t.Fatal("preview must not modify the file")
	}
	out, err = e.Run(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"func A","new_string":"func Alpha"}`))
	if err != nil || !strings.HasPrefix(out, "Edited sub/dir/f.go (1 replacement, +1 -1 lines)") {
		t.Fatalf("edit: %v %q", err, out)
	}
	// The result shows the file around the change, so the model does not
	// have to read it back.
	if !strings.Contains(out, "     3\tfunc Alpha() {}") {
		t.Fatalf("edit result should quote the changed region: %q", out)
	}
	if _, err := e.Run(context.Background(), raw(`{"path":"sub/dir/f.go","old_string":"() {}","new_string":"() { return }","replace_all":true}`)); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "sub/dir/f.go"))
	want := "package x\n\nfunc Alpha() { return }\nfunc B() { return }\n"
	if string(got) != want {
		t.Fatalf("got %q", got)
	}
	// Overwrite preserves mode.
	os.Chmod(filepath.Join(root, "sub/dir/f.go"), 0o755)
	if prev, err := w.Preview(context.Background(), raw(`{"path":"sub/dir/f.go","content":"x"}`)); err != nil || !strings.Contains(prev, "-package x\n") || !strings.Contains(prev, "+x\n") {
		t.Fatalf("write preview: %v\n%s", err, prev)
	}
	if prev, err := w.Preview(context.Background(), raw(`{"path":"brand/new.txt","content":"a\nb\n"}`)); err != nil || prev != "--- brand/new.txt\n+++ brand/new.txt\n@@ -1,0 +1,2 @@\n+a\n+b\n" {
		t.Fatalf("new file preview: %v\n%q", err, prev)
	}
	// Dropping only the final newline is a change, and the prompt must not
	// call it "identical".
	if prev, err := w.Preview(context.Background(), raw(`{"path":"sub/dir/f.go","content":"package x\n\nfunc Alpha() { return }\nfunc B() { return }"}`)); err != nil || strings.Contains(prev, "identical") || !strings.Contains(prev, "newline") {
		t.Fatalf("newline-only preview: %v %q", err, prev)
	}
	if prev, err := w.Preview(context.Background(), raw(`{"path":"sub/dir/f.go","content":"package x\n\nfunc Alpha() { return }\nfunc B() { return }\n"}`)); err != nil || !strings.Contains(prev, "identical") {
		t.Fatalf("identical preview: %v %q", err, prev)
	}
	if out, err := w.Run(context.Background(), raw(`{"path":"sub/dir/f.go","content":"x"}`)); err != nil || out != "Overwrote sub/dir/f.go (+1 -4 lines)" {
		t.Fatalf("overwrite: %v %q", err, out)
	}
	st, _ := os.Stat(filepath.Join(root, "sub/dir/f.go"))
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o755 {
		t.Fatalf("mode not preserved: %v", st.Mode())
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(filepath.Join(root, "sub/dir"))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestListDir(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "d"), 0o755)
	os.WriteFile(filepath.Join(root, "b.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "a.txt"), nil, 0o644)
	l := ListDir{Root: root}
	out, err := l.Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "a.txt\nb.txt\nd/" {
		t.Fatalf("got %q", out)
	}
	if out, _ := l.Run(context.Background(), raw(`{"path":"d"}`)); out != "(empty directory)" {
		t.Fatalf("got %q", out)
	}
}

func TestRegistryDefsSortedAndDuplicatePanics(t *testing.T) {
	r := NewRegistry(WriteFile{}, ReadFile{}, ListDir{})
	defs := r.Defs()
	if len(defs) != 3 || defs[0].Name != "list_dir" || defs[1].Name != "read_file" || defs[2].Name != "write_file" {
		t.Fatalf("defs = %+v", defs)
	}
	for _, d := range defs {
		if !json.Valid(d.InputSchema) {
			t.Errorf("%s: invalid schema", d.Name)
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on duplicate")
		}
	}()
	NewRegistry(ReadFile{}, ReadFile{})
}

// TestEditFileList checks that several edits to one file go in a single
// call, in order, and that a bad one leaves the file untouched.
func TestEditFileList(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "f.go")
	if err := os.WriteFile(path, []byte("package x\n\nfunc A() {}\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := EditFile{Root: root}
	in := raw(`{"path":"f.go","edits":[{"old_string":"func A","new_string":"func Alpha"},{"old_string":"func B","new_string":"func Beta"}]}`)
	out, err := e.Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "Edited f.go (2 replacements, +2 -2 lines)") {
		t.Fatalf("got %q", out)
	}
	got, _ := os.ReadFile(path)
	if want := "package x\n\nfunc Alpha() {}\nfunc Beta() {}\n"; string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// The preview of a list is the diff of the whole batch.
	if err := os.WriteFile(path, []byte("package x\n\nfunc A() {}\nfunc B() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev, err := e.Preview(context.Background(), in)
	if err != nil || !strings.Contains(prev, "+func Alpha() {}") || !strings.Contains(prev, "+func Beta() {}") {
		t.Fatalf("preview: %v\n%s", err, prev)
	}
	// One bad edit fails the whole call and writes nothing.
	bad := raw(`{"path":"f.go","edits":[{"old_string":"func A","new_string":"func Alpha"},{"old_string":"missing","new_string":"x"}]}`)
	if _, err := e.Run(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "edit 2 of 2") {
		t.Fatalf("expected the second edit to be named: %v", err)
	}
	got, _ = os.ReadFile(path)
	if strings.Contains(string(got), "Alpha") {
		t.Fatalf("a failed batch must not write: %q", got)
	}
}

// TestEditFileByLine covers the cheaper locator: line ranges instead of
// retyping the text being replaced.
func TestEditFileByLine(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "f.go")
	orig := "package x\n\nfunc A() {}\nfunc B() {}\nfunc C() {}\n"
	write := func() {
		if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write()
	e := EditFile{Root: root}

	out, err := e.Run(context.Background(), raw(`{"path":"f.go","from_line":3,"to_line":3,"new_string":"func Alpha() {}"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := "package x\n\nfunc Alpha() {}\nfunc B() {}\nfunc C() {}\n"; string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// The result quotes what the range actually held: a line number is a
	// claim nothing in the input checks.
	if !strings.Contains(out, "replaced line 3: func A() {}") {
		t.Fatalf("result must say what it replaced: %q", out)
	}

	// Several line edits in one call are all numbered against the file as
	// it was before the call, so the model need not track its own shifts.
	write()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.go","edits":[
{"from_line":3,"to_line":3,"new_string":"func Alpha() {}\nfunc Extra() {}"},
{"from_line":5,"to_line":5,"new_string":"func Gamma() {}"}]}`)); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if want := "package x\n\nfunc Alpha() {}\nfunc Extra() {}\nfunc B() {}\nfunc Gamma() {}\n"; string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}

	// Deleting a range.
	write()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.go","from_line":3,"to_line":4,"new_string":""}`)); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if want := "package x\n\nfunc C() {}\n"; string(got) != want {
		t.Fatalf("delete: got %q want %q", got, want)
	}

	// Refusals, each leaving the file alone.
	write()
	for _, tc := range []struct{ in, want string }{
		{`{"path":"f.go","from_line":9,"to_line":9,"new_string":"x"}`, "past the end"},
		{`{"path":"f.go","from_line":4,"to_line":2,"new_string":"x"}`, "before from_line"},
		{`{"path":"f.go","from_line":0,"to_line":0,"old_string":"nothing here","new_string":"x"}`, "not found"},
		{`{"path":"f.go","edits":[{"from_line":3,"to_line":4,"new_string":"x"},{"from_line":4,"to_line":5,"new_string":"y"}]}`, "both cover line 4"},
		{`{"path":"f.go","edits":[{"from_line":3,"to_line":3,"new_string":"x"},{"old_string":"func C","new_string":"y"}]}`, "locate itself the same way"},
	} {
		if _, err := e.Run(context.Background(), raw(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("input %s: expected %q, got %v", tc.in, tc.want, err)
		}
	}
	if got, _ = os.ReadFile(path); string(got) != orig {
		t.Fatalf("a refused edit must not write: %q", got)
	}

	// Both a position and old_string: the text wins when it is unique,
	// whatever line the model thought it was on.
	write()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.go","from_line":5,"to_line":5,"old_string":"func A() {}","new_string":"func Alpha() {}"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ = os.ReadFile(path); !strings.Contains(string(got), "func Alpha() {}\nfunc B() {}") {
		t.Fatalf("unique text: got %q", got)
	}
	// ... and the position wins when the text is not unique.
	write()
	os.WriteFile(path, []byte("package x\n\nx := 1\nx := 1\n"), 0o644)
	if _, err := e.Run(context.Background(), raw(`{"path":"f.go","from_line":4,"to_line":4,"old_string":"x := 1","new_string":"y := 2"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ = os.ReadFile(path); string(got) != "package x\n\nx := 1\ny := 2\n" {
		t.Fatalf("position: got %q", got)
	}

	// A file with no trailing newline keeps not having one.
	noEnd := filepath.Join(root, "g.txt")
	os.WriteFile(noEnd, []byte("one\ntwo"), 0o644)
	if _, err := e.Run(context.Background(), raw(`{"path":"g.txt","from_line":1,"to_line":1,"new_string":"ONE"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ = os.ReadFile(noEnd); string(got) != "ONE\ntwo" {
		t.Fatalf("trailing newline changed: %q", got)
	}

	// The ablation withdraws the form entirely.
	write()
	if _, err := (EditFile{Root: root, NoLines: true}).Run(context.Background(),
		raw(`{"path":"f.go","from_line":3,"to_line":3,"new_string":"x"}`)); err == nil || !strings.Contains(err.Error(), "old_string only") {
		t.Fatalf("expected the line form to be withdrawn, got %v", err)
	}
	if d := (EditFile{Root: root, NoLines: true}).Description(); strings.Contains(d, "from_line") {
		t.Fatal("the withdrawn form must not be advertised")
	}
}

// FuzzEditFileLines checks the invariants of the line-range form against
// arbitrary input: it must never panic, never lose or invent a trailing
// newline, and never write a file it reported an error for. Line ranges
// are a new way to destroy the wrong part of a file, and --yolo runs them
// without a human looking at the diff.
func FuzzEditFileLines(f *testing.F) {
	f.Add("a\nb\nc\n", 1, 1, "X")
	f.Add("a\nb\nc", 2, 3, "")
	f.Add("", 1, 1, "x")
	f.Add("only\n", 1, 1, "one\ntwo\nthree")
	f.Add("a\nb\nc\n", 3, 1, "bad range")
	f.Fuzz(func(t *testing.T, body string, from, to int, repl string) {
		// Keep the inputs in a range where the interesting cases live.
		if len(body) > 4000 || len(repl) > 400 || from < -5 || from > 60 || to < -5 || to > 60 {
			t.Skip()
		}
		root := t.TempDir()
		path := filepath.Join(root, "f.txt")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Skip()
		}
		in, err := json.Marshal(map[string]any{
			"path": "f.txt", "from_line": from, "to_line": to, "new_string": repl,
		})
		if err != nil {
			t.Skip()
		}
		out, runErr := EditFile{Root: root}.Run(context.Background(), json.RawMessage(in))
		after, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("the file is gone after an edit: %v", readErr)
		}
		if runErr != nil {
			if string(after) != body {
				t.Fatalf("a refused edit wrote anyway:\nbefore %q\nafter  %q\nerr %v", body, after, runErr)
			}
			return
		}
		got := string(after)
		// A file that ended with a newline still does, and one that did
		// not still does not: silently changing it churns every diff.
		// A replacement that itself ends in a newline is asking for a
		// final empty line, so it is exempt.
		if !strings.HasSuffix(repl, "\n") && got != "" && body != "" &&
			strings.HasSuffix(body, "\n") != strings.HasSuffix(got, "\n") {
			t.Fatalf("trailing newline changed: before %q after %q repl %q", body, got, repl)
		}
		// The result must say which lines it replaced, or a mistargeted
		// range is invisible.
		if !strings.Contains(out, "replaced line") {
			t.Fatalf("no account of what was replaced: %q", out)
		}
	})
}

// TestEditFileDuplicateLineEdits: a real model sent the same line edit
// three times. Repeating a range with the same replacement is the model
// saying one thing twice, not a conflict, and refusing it costs a round
// trip to be told something unambiguous. Disagreeing edits still fail.
func TestEditFileDuplicateLineEdits(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "v.go")
	orig := "package v\n\nfunc V(s string) bool {\n\treturn true\n}\n"
	os.WriteFile(path, []byte(orig), 0o644)
	e := EditFile{Root: root}

	in := raw(`{"path":"v.go","edits":[
{"from_line":4,"to_line":4,"new_string":"\treturn len(s) > 0"},
{"from_line":4,"to_line":4,"new_string":"\treturn len(s) > 0"},
{"from_line":4,"to_line":4,"new_string":"\treturn len(s) > 0"}]}`)
	if _, err := e.Run(context.Background(), in); err != nil {
		t.Fatalf("identical repeats should collapse: %v", err)
	}
	got, _ := os.ReadFile(path)
	if want := "package v\n\nfunc V(s string) bool {\n\treturn len(s) > 0\n}\n"; string(got) != want {
		t.Fatalf("got %q want %q", got, want)
	}

	// Two edits to the same line that disagree cannot be resolved.
	os.WriteFile(path, []byte(orig), 0o644)
	bad := raw(`{"path":"v.go","edits":[
{"from_line":4,"to_line":4,"new_string":"\treturn a"},
{"from_line":4,"to_line":4,"new_string":"\treturn b"}]}`)
	if _, err := e.Run(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "different replacements") {
		t.Fatalf("disagreeing edits must still fail: %v", err)
	}
	if got, _ = os.ReadFile(path); string(got) != orig {
		t.Fatal("a refused batch must not write")
	}
	// Overlapping ranges that disagree are still refused.
	os.WriteFile(path, []byte(orig), 0o644)
	overlap := raw(`{"path":"v.go","edits":[
{"from_line":3,"to_line":4,"new_string":"x"},
{"from_line":4,"to_line":5,"new_string":"y"}]}`)
	if _, err := e.Run(context.Background(), overlap); err == nil {
		t.Fatal("overlapping ranges must still fail")
	}
}

// TestActionableErrors: an error the model cannot act on costs a whole
// round trip. Both of these came from watching a real model fail.
func TestActionableErrors(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "pkg"), 0o755)
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("one\ntwo\n"), 0o644)

	// Reading a directory should name the tools that do the job.
	_, err := ReadFile{Root: root}.Run(context.Background(), raw(`{"path":"pkg"}`))
	if err == nil || !strings.Contains(err.Error(), "list_dir") {
		t.Fatalf("want a pointer to list_dir, got %v", err)
	}

	// A replacement with no location says so, rather than naming an
	// empty field the model may not have known it was sending.
	_, err = EditFile{Root: root}.Run(context.Background(), raw(`{"path":"f.txt","new_string":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "not where") {
		t.Fatalf("want a message about the missing location, got %v", err)
	}
	if !strings.Contains(err.Error(), "from_line") {
		t.Fatalf("the message should name both ways to locate an edit: %v", err)
	}
}

// TestEditFileRepairsMalformedEdits: both shapes were sent by real models.
// Refusing them costs a round trip to say something unambiguous.
func TestEditFileRepairsMalformedEdits(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "f.txt")
	orig := "one\ntwo\nthree\n"
	e := EditFile{Root: root}
	reset := func() { os.WriteFile(path, []byte(orig), 0o644) }

	// The array double-encoded as a JSON string.
	reset()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.txt","edits":"[{\"old_string\":\"one\",\"new_string\":\"ONE\"}]"}`)); err != nil {
		t.Fatalf("a double-encoded edits array should be repaired: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "ONE\ntwo\nthree\n" {
		t.Fatalf("got %q", got)
	}

	// A single edit object where a list is expected.
	reset()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.txt","edits":{"old_string":"two","new_string":"TWO"}}`)); err != nil {
		t.Fatalf("a lone edit object should be wrapped: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "one\nTWO\nthree\n" {
		t.Fatalf("got %q", got)
	}

	// A single object, double-encoded, is both mistakes at once.
	reset()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.txt","edits":"{\"old_string\":\"three\",\"new_string\":\"THREE\"}"}`)); err != nil {
		t.Fatalf("both mistakes together should still be repaired: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "one\ntwo\nTHREE\n" {
		t.Fatalf("got %q", got)
	}

	// Nonsense is left alone so it fails with the normal error, not here.
	reset()
	if _, err := e.Run(context.Background(), raw(`{"path":"f.txt","edits":"not json at all"}`)); err == nil {
		t.Fatal("unrepairable input should still be refused")
	}
	if got, _ := os.ReadFile(path); string(got) != orig {
		t.Fatal("a refused edit must not write")
	}
}

// TestToolResultsNameFilesRelatively: a tool given an absolute path under
// the root reports the file by its relative name, which is what the user
// and the model read; a path outside the root is left as it is.
func TestToolResultsNameFilesRelatively(t *testing.T) {
	root := t.TempDir()
	if got := displayPath(root, filepath.Join(root, "pkg", "a.go")); got != "pkg/a.go" {
		t.Fatalf("got %q", got)
	}
	if got := displayPath(root, "pkg/a.go"); got != "pkg/a.go" {
		t.Fatalf("relative stays: %q", got)
	}
	if got := displayPath(root, "/elsewhere/a.go"); got != "/elsewhere/a.go" {
		t.Fatalf("outside stays: %q", got)
	}
}

// A path that does not exist yet is still confined: a symlinked ancestor
// pointing out of the root would otherwise let write_file create a file
// anywhere on the machine, since EvalSymlinks fails on the missing leaf
// and the check used to be skipped entirely.
func TestWriteThroughSymlinkedDirRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w := WriteFile{Root: root}
	if _, err := w.Run(context.Background(), raw(`{"path":"link/new.txt","content":"x"}`)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("write through symlinked dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("file was created outside the workspace")
	}
	// Deeper: the missing tail is several segments long.
	if _, err := w.Run(context.Background(), raw(`{"path":"link/a/b/c.txt","content":"x"}`)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("deep write through symlinked dir: %v", err)
	}
	// An ordinary new file inside the root is still allowed.
	if _, err := w.Run(context.Background(), raw(`{"path":"sub/ok.txt","content":"x"}`)); err != nil {
		t.Fatalf("ordinary new file: %v", err)
	}
}

// An edit to a file reached through a symlink inside the workspace
// changes the file the link names and leaves the link a link. It used to
// replace the link with an edited copy, so CLAUDE.md -> AGENTS.md split
// into two files and AGENTS.md never saw the edit.
func TestEditThroughAnInWorkspaceSymlinkKeepsTheLink(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, ws := range []*Workspace{nil, NewLocal(root)} {
		e := EditFile{Root: root, WS: ws}
		if _, err := e.Run(context.Background(), editIn("CLAUDE.md", "two", "three")); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Lstat(filepath.Join(root, "CLAUDE.md")); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the link is gone: %v %v", st, err)
		}
		if data, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); string(data) != "one\nthree\n" {
			t.Fatalf("the target was not edited: %q", data)
		}
		os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("one\ntwo\n"), 0o644)
	}
}

// A runaway model can emit a write far larger than any file in the
// workspace before a token or cost budget notices — the write executes
// first — so the size itself is the tripwire.
func TestWriteAndEditRefuseOverTheCeiling(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	w := WriteFile{Root: root}
	in := `{"path":"big.txt","content":` + mustJSON(strings.Repeat("x", MaxWriteBytes+1)) + `}`
	_, err := w.Run(ctx, raw(in))
	if err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("write over the ceiling: err = %v", err)
	}
	if _, serr := os.Stat(filepath.Join(root, "big.txt")); serr == nil {
		t.Fatal("the oversized write landed anyway")
	}

	e := EditFile{Root: root}
	// A new_string over the cap is refused before anything is read.
	in = `{"path":"f.txt","old_string":"a","new_string":` + mustJSON(strings.Repeat("y", MaxWriteBytes+1)) + `}`
	if _, err := e.Run(ctx, raw(in)); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("edit over the ceiling: err = %v", err)
	}
	// A replacement under the cap multiplied by replace_all past it is
	// refused too, and the file is left exactly as it was.
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("x\nx\nx\n"), 0o644)
	mid := strings.Repeat("y", MaxWriteBytes/2+1) // under the cap alone
	in = `{"path":"f.txt","old_string":"x","new_string":` + mustJSON(mid) + `,"replace_all":true}`
	_, err = e.Run(ctx, raw(in))
	if err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("multiplied edit over the ceiling: err = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "x\nx\nx\n" {
		t.Fatalf("refused edit changed the file: %q", got)
	}
}

// A huge directory is read, sorted and joined in full only for the
// output to be clipped: past the cap the listing says so instead, and
// the read itself stops at the cap.
func TestListDirCapsEntries(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"m.txt", "z.txt", "a.txt"} {
		os.WriteFile(filepath.Join(root, name), nil, 0o644)
	}
	for i := 0; i < maxDirEntries-2; i++ {
		os.WriteFile(filepath.Join(root, fmt.Sprintf("f%04d.txt", i)), nil, 0o644)
	}
	l := ListDir{Root: root}
	out, err := l.Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != maxDirEntries+1 {
		t.Fatalf("%d lines: first=%q tail=%q", len(lines), lines[0], lines[len(lines)-3:])
	}
	if lines[0] != "a.txt" || lines[1] != "f0000.txt" {
		t.Fatalf("prefix not sorted: %q, %q", lines[0], lines[1])
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, "capped at 2000") {
		t.Fatalf("missing cap note: %q", last)
	}
	// An exactly-full directory does not claim there is more.
	for i := 0; i < 3; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("f%04d.txt", i)))
	}
	out, err = l.Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "capped") {
		t.Fatalf("spurious cap note: %q", strings.Split(out, "\n")[0])
	}
}

// The write ceiling is what stands between a runaway model and the disk,
// and it was measured on the text rather than on the bytes. A UTF-16
// file keeps its charset through a write, so content that passed the
// 8 MiB check landed as 16 MiB.
func TestWriteCeilingMeasuresTheEncodedBytes(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	p := filepath.Join(root, "u16.txt")
	// A UTF-16LE file with a BOM: the shape a write has to preserve.
	orig := append([]byte{0xff, 0xfe}, encodeUTF16("hello\n", false)...)
	if err := os.WriteFile(p, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	// Under the ceiling as UTF-8, over it once every rune costs two bytes.
	body := strings.Repeat("a", MaxWriteBytes/2+1)

	w := WriteFile{Root: root}
	if _, err := w.Run(ctx, raw(`{"path":"u16.txt","content":`+mustJSON(body)+`}`)); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("write over the encoded ceiling: err = %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(orig) {
		t.Fatalf("the refused write changed the file: %d bytes", len(got))
	}

	e := EditFile{Root: root}
	in := `{"path":"u16.txt","old_string":"hello","new_string":` + mustJSON(body) + `}`
	if _, err := e.Run(ctx, raw(in)); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("edit over the encoded ceiling: err = %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(orig) {
		t.Fatalf("the refused edit changed the file: %d bytes", len(got))
	}
}

// A listing is capped at an entry count, which says nothing about bytes:
// 2000 names at the length a filesystem allows is half a megabyte, twice
// what a tool result may be. And the cap used to cut before the sort, so
// which names survived came from the directory stream's order — the same
// call on the same unchanged directory could answer differently.
func TestListDirCapIsBoundedAndOrdered(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("n", 200)
	for i := 0; i < maxDirEntries+50; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%s%04d.txt", long, i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l := ListDir{Root: root}
	out, err := l.Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > textfmt.MaxOutput {
		t.Errorf("listing is %d bytes, over the %d-byte tool output cap", len(out), textfmt.MaxOutput)
	}
	first := strings.SplitN(out, "\n", 2)[0]
	if want := long + "0000.txt"; first != want {
		t.Errorf("first line = %q, want %q — the cap cut before the sort", first, want)
	}
	again, err := l.Run(context.Background(), nil)
	if err != nil || again != out {
		t.Errorf("two listings of an unchanged directory differ")
	}
}

// NoEcho returns the summary line alone; by default the changed region
// follows it.
func TestEditFileNoEcho(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "f.go")
	for _, noEcho := range []bool{false, true} {
		if err := os.WriteFile(path, []byte("package x\n\nfunc A() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := EditFile{Root: root, NoEcho: noEcho}.Run(context.Background(), raw(`{"path":"f.go","old_string":"func A","new_string":"func Alpha"}`))
		if err != nil {
			t.Fatal(err)
		}
		if echoed := strings.Contains(out, "func Alpha"); echoed == noEcho {
			t.Fatalf("NoEcho=%v: %q", noEcho, out)
		}
	}
}

// An extra directory is the one that was granted, for the file tools as
// for the sandbox: a link pointed elsewhere since opens nothing new.
func TestExtraDirStaysWhereItWasGranted(t *testing.T) {
	base := t.TempDir()
	granted, other, link := filepath.Join(base, "granted"), filepath.Join(base, "other"), filepath.Join(base, "link")
	for _, d := range []string{granted, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "x.txt"), []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(granted, link); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	ws := NewLocal(root)
	if err := ws.AddDir(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	in := raw(`{"path":` + mustJSON(filepath.Join(link, "x.txt")) + `}`)
	if out, err := (ReadFile{Root: root, WS: ws}).Run(context.Background(), in); err == nil {
		t.Fatalf("read through the repointed link: %q", out)
	}
	if err := ws.AddDir(link); err != nil {
		t.Fatal(err)
	}
	if out, err := (ReadFile{Root: root, WS: ws}).Run(context.Background(), in); err != nil || !strings.Contains(out, "theirs") {
		t.Fatalf("granted again: %v %q", err, out)
	}
}
