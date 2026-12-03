package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

// TestEditContentEmptyFile: an empty file has no text to name, so the
// restatement is refused rather than written as an unanchored edit.
func TestEditContentEmptyFile(t *testing.T) {
	if _, err := (EditFile{}).WithContent(editIn("a.txt", "", "x"), "", "x"); err == nil {
		t.Fatal("WithContent accepted an empty before")
	}
}
