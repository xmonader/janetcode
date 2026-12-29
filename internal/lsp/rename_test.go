package lsp

import (
	"path/filepath"
	"strings"
	"testing"
)

func edit(line, from, to int, text string) textEdit {
	return textEdit{Range: lspRange{Start: lspPosition{line, from}, End: lspPosition{line, to}}, NewText: text}
}

func TestApplyTextEditsCountsUTF16(t *testing.T) {
	// é is two bytes and one unit, 😀 four bytes and two units.
	data := []byte("x := \"é😀\"; old := 1\r\nold = 2\n")
	after, n, err := applyTextEdits(data, []textEdit{edit(1, 0, 3, "new"), edit(0, 12, 15, "new"), edit(0, 12, 15, "new")})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(after); got != "x := \"é😀\"; new := 1\r\nnew = 2\n" || n != 2 {
		t.Fatalf("n=%d after=%q", n, got)
	}
}

func TestApplyTextEditsRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		data  string
		edits []textEdit
		want  string
	}{
		"overlap":            {"abcdef\n", []textEdit{edit(0, 0, 3, "x"), edit(0, 2, 4, "y")}, "overlap"},
		"same range":         {"abcdef\n", []textEdit{edit(0, 0, 3, "x"), edit(0, 0, 3, "y")}, "overlap"},
		"past the line":      {"ab\ncd\n", []textEdit{edit(0, 1, 5, "x")}, "not in the line"},
		"past the file":      {"ab\n", []textEdit{edit(4, 0, 1, "x")}, "outside the file"},
		"inside a surrogate": {"😀a\n", []textEdit{edit(0, 1, 3, "x")}, "not in the line"},
		"backwards":          {"abcdef\n", []textEdit{edit(0, 3, 1, "x")}, "before it starts"},
		"not UTF-8":          {"\xff\n", []textEdit{edit(0, 0, 0, "x")}, "UTF-8"},
	} {
		if _, _, err := applyTextEdits([]byte(c.data), c.edits); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestDecodeWorkspaceEdit(t *testing.T) {
	files, err := decodeWorkspaceEdit([]byte(`{"changes":{"file:///b.go":[],"file:///a.go":[]}}`))
	if err != nil || len(files) != 2 || files[0].path != filepath.FromSlash("/a.go") {
		t.Fatalf("files=%+v err=%v", files, err)
	}
	// documentChanges wins over changes.
	files, err = decodeWorkspaceEdit([]byte(`{"changes":{"file:///a.go":[]},"documentChanges":[{"textDocument":{"uri":"file:///c.go","version":3},"edits":[]}]}`))
	if err != nil || len(files) != 1 || files[0].path != filepath.FromSlash("/c.go") || *files[0].version != 3 {
		t.Fatalf("files=%+v err=%v", files, err)
	}
	for in, want := range map[string]string{
		`{"documentChanges":[{"kind":"rename","oldUri":"file:///a","newUri":"file:///b"}]}`:                                     "rename a file",
		`{"documentChanges":[{"kind":"create","uri":"file:///a"}]}`:                                                             "create a file",
		`{"documentChanges":[{"kind":"delete","uri":"file:///a"}]}`:                                                             "delete a file",
		`{"changes":{"untitled:x":[]}}`:                                                                                         "not a file",
		`{"documentChanges":[{"textDocument":{"uri":"file:///a"},"edits":[]},{"textDocument":{"uri":"file:///a"},"edits":[]}]}`: "twice",
	} {
		if _, err := decodeWorkspaceEdit([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", in, err, want)
		}
	}
}

func TestIdentPosition(t *testing.T) {
	lines := []string{"// café is here", `s := "café"`, "cafés := 1", "  é := café(1)", "func café() {}"}
	line, col, err := identPosition(lines, Point{Symbol: "café"})
	if err != nil || line != 4 || col != 5 {
		t.Fatalf("declaration: %d:%d %v", line, col, err)
	}
	line, col, err = identPosition(lines, Point{Symbol: "café", Line: 4})
	if err != nil || line != 3 || col != 7 {
		t.Fatalf("on a line: %d:%d %v", line, col, err)
	}
	if _, _, err := identPosition(lines, Point{Symbol: "café", Line: 3}); err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("a longer name matched: %v", err)
	}
}
