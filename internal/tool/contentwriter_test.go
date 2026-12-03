package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestContentWriterRestatesTheCall: the user's version of a proposed file,
// turned back into an input by WithContent, is what the same tool then
// writes, in the shape the file already had (CRLF here), through the
// tool's own checks.
func TestContentWriterRestatesTheCall(t *testing.T) {
	ctx := context.Background()
	for name, mk := range map[string]func(root string) (ContentWriter, Tool, json.RawMessage){
		"edit_file": func(root string) (ContentWriter, Tool, json.RawMessage) {
			e := EditFile{Root: root, Seen: &Seen{}}
			return e, e, editIn("a.txt", "two", "TWO")
		},
		"write_file": func(root string) (ContentWriter, Tool, json.RawMessage) {
			w := WriteFile{Root: root, Seen: &Seen{}}
			in, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "model\r\n"})
			return w, w, in
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p := filepath.Join(root, "a.txt")
			os.WriteFile(p, []byte("one\r\ntwo\r\n"), 0o644)
			cw, tl, in := mk(root)
			if ws, ok := tl.(WriteFile); ok {
				// write_file refuses to overwrite a file it never read.
				data, _ := os.ReadFile(p)
				ws.Seen.Record(p, data)
			}
			path, before, _, err := cw.Result(ctx, in)
			if err != nil || path != p {
				t.Fatalf("Result = %q, %v", path, err)
			}
			edited, err := cw.WithContent(in, before, "one\nmine\n")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tl.Run(ctx, edited); err != nil {
				t.Fatalf("run: %v", err)
			}
			if data, _ := os.ReadFile(p); string(data) != "one\r\nmine\r\n" {
				t.Fatalf("file = %q, want the user's version with its CRLF kept", data)
			}
		})
	}
}

// TestEditContentRefusesAChangedFile: the restated edit names the whole
// file the user was shown, so a change made while the user was editing
// is not silently overwritten.
func TestEditContentRefusesAChangedFile(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	os.WriteFile(p, []byte("one\ntwo\n"), 0o644)
	e := EditFile{Root: root}
	in := editIn("a.txt", "two", "TWO")
	_, before, _, err := e.Result(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := e.WithContent(in, before, "mine\n")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("one\nchanged meanwhile\n"), 0o644)
	if _, err := e.Run(ctx, edited); err == nil {
		t.Fatal("the user's version overwrote a file that changed under it")
	}
	if data, _ := os.ReadFile(p); string(data) != "one\nchanged meanwhile\n" {
		t.Fatalf("file = %q", data)
	}
}

// TestWholeFileFormHoldsTheContentOnce: the replayed call carries the
// user's text once and a hash of what it replaces, not the earlier file
// again as an old_string, and an empty file needs no special handling.
func TestWholeFileFormHoldsTheContentOnce(t *testing.T) {
	ctx := context.Background()
	for _, before := range []string{"one\ntwo\n", ""} {
		root := t.TempDir()
		p := filepath.Join(root, "a.txt")
		os.WriteFile(p, []byte(before), 0o644)
		e := EditFile{Root: root}
		in, err := e.WithContent(editIn("a.txt", "x", "y"), before, "UNIQUE-MARKER\n")
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(in), "UNIQUE-MARKER") + strings.Count(string(in), "old_string"); n != 1 {
			t.Fatalf("input restates the file: %s", in)
		}
		if _, err := e.Run(ctx, in); err != nil {
			t.Fatalf("before=%q: %v", before, err)
		}
		if data, _ := os.ReadFile(p); string(data) != "UNIQUE-MARKER\n" {
			t.Fatalf("file = %q", data)
		}
	}
}

// TestWholeFileFormRefusesAChangedFile: a file that moved on after the
// proposal, even by whitespace that fuzzy matching would forgive, is left
// alone, for edit_file and write_file alike.
func TestWholeFileFormRefusesAChangedFile(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		mk   func(root string) (ContentWriter, Tool, json.RawMessage)
	}{
		{"edit_file", func(root string) (ContentWriter, Tool, json.RawMessage) {
			e := EditFile{Root: root}
			return e, e, editIn("a.txt", "two", "TWO")
		}},
		{"write_file", func(root string) (ContentWriter, Tool, json.RawMessage) {
			w := WriteFile{Root: root}
			in, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "model\n"})
			return w, w, in
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			p := filepath.Join(root, "a.txt")
			os.WriteFile(p, []byte("one\ntwo\n"), 0o644)
			cw, tl, in := tc.mk(root)
			_, before, _, err := cw.Result(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			edited, _ := cw.WithContent(in, before, "mine\n")
			os.WriteFile(p, []byte("one\ntwo \n"), 0o644) // trailing space only
			_, err = tl.Run(ctx, edited)
			if err == nil || !strings.Contains(err.Error(), "changed while you were editing it; nothing was written") {
				t.Fatalf("err = %v", err)
			}
			if !ChangedNothing(err) {
				t.Fatalf("a refusal must say nothing changed: %v", err)
			}
			if data, _ := os.ReadFile(p); string(data) != "one\ntwo \n" {
				t.Fatalf("file = %q", data)
			}
		})
	}
}

// TestWholeFileFormIsNotOfferedToTheModel: neither schema names it, and
// edit_file does not take a bare content field from the model.
func TestWholeFileFormIsNotOfferedToTheModel(t *testing.T) {
	for _, tl := range []Tool{EditFile{}, WriteFile{}} {
		if strings.Contains(string(tl.Schema()), ExpectedSHA256Key) {
			t.Errorf("%s advertises %s", tl.Name(), ExpectedSHA256Key)
		}
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o644)
	in, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "x\n"})
	if _, err := (EditFile{Root: root}).Run(context.Background(), in); err == nil {
		t.Fatal("edit_file took a whole-file content from the model with no precondition")
	}
	if got := StripInternal(json.RawMessage(`{"path":"a","content":"x","expected_sha256":"h"}`)); strings.Contains(string(got), ExpectedSHA256Key) {
		t.Fatalf("not stripped: %s", got)
	}
	plain := json.RawMessage(`{"path":"a",  "content":"x"}`)
	if string(StripInternal(plain)) != string(plain) {
		t.Fatal("an input without the field was rewritten")
	}
}
