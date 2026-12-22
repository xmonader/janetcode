package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDecodeEncodeRoundTrip(t *testing.T) {
	cases := []struct {
		name    string
		raw     []byte
		want    string
		charset string
		bom     bool
		crlf    bool
	}{
		{"plain", []byte("a\nb\n"), "a\nb\n", "utf-8", false, false},
		{"utf8 bom", []byte("\xef\xbb\xbfa\nb\n"), "a\nb\n", "utf-8", true, false},
		{"crlf", []byte("a\r\nb\r\n"), "a\nb\n", "utf-8", false, true},
		{"utf8 bom crlf", []byte("\xef\xbb\xbfa\r\nb\r\n"), "a\nb\n", "utf-8", true, true},
		{"utf16le", append([]byte{0xff, 0xfe}, encodeUTF16("a\nb\n", false)...), "a\nb\n", "utf-16le", true, false},
		{"utf16be", append([]byte{0xfe, 0xff}, encodeUTF16("a\nb\n", true)...), "a\nb\n", "utf-16be", true, false},
		{"utf16le crlf", append([]byte{0xff, 0xfe}, encodeUTF16("a\r\nb\r\n", false)...), "a\nb\n", "utf-16le", true, true},
		// 0xe9 is é in Latin-1 and not valid UTF-8.
		{"latin-1", []byte("caf\xe9\n"), "café\n", "latin-1", false, false},
	}
	for _, c := range cases {
		text, f := decodeText(c.raw)
		if text != c.want {
			t.Errorf("%s: text = %q, want %q", c.name, text, c.want)
		}
		if f.Charset != c.charset || (f.BOM != "") != c.bom || f.CRLF != c.crlf {
			t.Errorf("%s: form = %+v", c.name, f)
		}
		if back := encodeText(text, f); string(back) != string(c.raw) {
			t.Errorf("%s: re-encoded %q, want %q", c.name, back, c.raw)
		}
	}
}

// An edit must not rewrite every line of a Windows file, nor drop its mark.
func TestEditKeepsBOMAndCRLF(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	os.WriteFile(p, []byte("\xef\xbb\xbfone\r\ntwo\r\n"), 0o644)
	e := EditFile{Root: root}
	out, err := e.Run(context.Background(), editIn("a.txt", "two", "three"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "CRLF") || !strings.Contains(out, "byte-order mark") {
		t.Fatalf("the result should name the form it preserved: %q", out)
	}
	data, _ := os.ReadFile(p)
	if string(data) != "\xef\xbb\xbfone\r\nthree\r\n" {
		t.Fatalf("file = %q", data)
	}
}

func TestWriteKeepsTheFilesForm(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	os.WriteFile(p, []byte("\xff\xfe"+string(encodeUTF16("old\r\n", false))), 0o644)
	seen := &Seen{}
	if _, err := (ReadFile{Root: root, Seen: seen}).Run(context.Background(), json.RawMessage(`{"path":"a.txt"}`)); err != nil {
		t.Fatal(err)
	}
	w := WriteFile{Root: root, Seen: seen}
	if _, err := w.Run(context.Background(), json.RawMessage(`{"path":"a.txt","content":"new\n"}`)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	want := "\xff\xfe" + string(encodeUTF16("new\r\n", false))
	if string(data) != want {
		t.Fatalf("file = %q, want %q", data, want)
	}
	// A new file is plain UTF-8 with LF; nothing is invented.
	if _, err := w.Run(context.Background(), json.RawMessage(`{"path":"b.txt","content":"x\n"}`)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "x\n" {
		t.Fatalf("new file = %q", data)
	}
}

func TestReadNamesTheEncoding(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("caf\xe9\n"), 0o644)
	out, err := (ReadFile{Root: root}).Run(context.Background(), json.RawMessage(`{"path":"a.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "latin-1") {
		t.Fatalf("the read should name the charset it guessed: %q", out)
	}
	if !strings.Contains(out, "café") {
		t.Fatalf("the byte should have been decoded: %q", out)
	}
}

func TestBinaryIsRefusedAsTextButUTF16IsNot(t *testing.T) {
	if isBinary([]byte("ok\n")) {
		t.Fatal("plain text read as binary")
	}
	if !isBinary([]byte("a\x00b")) {
		t.Fatal("a NUL byte is binary")
	}
	// A NUL past the sniff window does not make the file binary.
	long := append(make([]byte, binarySniffBytes), 0)
	for i := range long[:binarySniffBytes] {
		long[i] = 'a'
	}
	if isBinary(long) {
		t.Fatal("a NUL past the first 4 KB should not count")
	}
	if isBinary(append([]byte{0xff, 0xfe}, encodeUTF16("hi", false)...)) {
		t.Fatal("UTF-16 is text")
	}

	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.bin"), []byte("bin\x00ary\n"), 0o644)
	_, err := (EditFile{Root: root}).Run(context.Background(), editIn("a.bin", "bin", "BIN"))
	var pr *ErrPriorRead
	if err == nil || !asPriorRead(err, &pr) || pr.Cause != CauseBinary {
		t.Fatalf("editing a binary file: %v", err)
	}
}

// Tool output is UTF-8 text the model reads; a cut that lands in the
// middle of a multi-byte character produces a replacement character at
// best and a decoding error at worst. Every place the tools shorten a
// line has to cut on a rune boundary.
func TestClippedOutputStaysValidUTF8(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("é", 400) // 800 bytes, no ASCII boundary at 90/500
	if err := os.WriteFile(filepath.Join(root, "u.txt"), []byte(long+"\n"+long+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := (Grep{Root: root}).Run(context.Background(), raw(`{"pattern":"é","path":"u.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out) {
		t.Fatal("grep clipped a long line mid-rune")
	}
	// A line-range edit quotes what it removed, clipped the same way.
	res, err := (EditFile{Root: root}).Run(context.Background(), raw(`{"path":"u.txt","from_line":1,"to_line":1,"new_string":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(res) {
		t.Fatal("edit_file quoted removed lines mid-rune")
	}
	// The quoting must not rewrite the file's own text either: the second
	// line is untouched and must still be whole.
	after, err := os.ReadFile(filepath.Join(root, "u.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != "x\n"+long+"\n" {
		t.Fatalf("edit corrupted the file: %q", string(after))
	}
}

// A file whose lines end both ways is not a CRLF file. It used to be
// taken for one on the strength of a single \r\n, and the first edit
// rewrote every LF line in it to CRLF — a one-line change that showed up
// as the whole file in the diff. Its endings are now left exactly as they
// are, whatever the edit touches.
func TestEditKeepsMixedLineEndings(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	orig := "one\ntwo\r\nthree\nfour\n"
	os.WriteFile(p, []byte(orig), 0o644)
	if _, err := (EditFile{Root: root}).Run(context.Background(), editIn("a.txt", "four", "FOUR")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if want := "one\ntwo\r\nthree\nFOUR\n"; string(data) != want {
		t.Fatalf("file = %q, want %q", data, want)
	}
	// A line-range edit on the line that has the \r\n.
	if _, err := (EditFile{Root: root}).Run(context.Background(), raw(`{"path":"a.txt","from_line":1,"to_line":1,"new_string":"ONE"}`)); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(p)
	if want := "ONE\ntwo\r\nthree\nFOUR\n"; string(data) != want {
		t.Fatalf("file = %q, want %q", data, want)
	}
	// Whole-line quoting still finds a line that ends in \r\n.
	if _, err := (EditFile{Root: root}).Run(context.Background(), editIn("a.txt", "two\nthree\n", "2\n3\n")); err != nil {
		t.Fatal(err)
	}
}

func asPriorRead(err error, out **ErrPriorRead) bool {
	return errors.As(err, out)
}

// Half a surrogate pair became U+FFFD and an odd last byte vanished, on
// lines the edit never touched. No tool that rewrites part of a file may
// take one it cannot write back.
func TestEditRefusesMalformedUTF16(t *testing.T) {
	for name, orig := range map[string]string{
		"lone surrogate":     "\xff\xfea\x00\n\x00\x00\xd8b\x00\n\x00",
		"odd last byte":      "\xff\xfea\x00\n\x00Z",
		"lone surrogate, be": "\xfe\xff\x00a\x00\n\xdc\x00",
	} {
		root := t.TempDir()
		for _, n := range []string{"a.txt", "a.go"} {
			if err := os.WriteFile(filepath.Join(root, n), []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ctx := context.Background()
		text, _ := decodeText([]byte(orig))
		whole, _ := json.Marshal(map[string]string{"path": "a.txt", "content": "c\n", ExpectedSHA256Key: ContentHash(text)})
		for tool, run := range map[string]func() (string, error){
			"edit_file": func() (string, error) { return EditFile{Root: root}.Run(ctx, editIn("a.txt", "a", "c")) },
			"edit_file by line": func() (string, error) {
				return EditFile{Root: root}.Run(ctx, raw(`{"path":"a.txt","from_line":1,"to_line":1,"new_string":"c"}`))
			},
			"edit_file, reviewed": func() (string, error) { return EditFile{Root: root}.Run(ctx, whole) },
			"apply_patch": func() (string, error) {
				return runPatch(t, root, "*** Begin Patch\n*** Update File: a.txt\n@@\n-a\n+c\n*** End Patch")
			},
			"ast_edit": func() (string, error) {
				return AstEdit{Root: root}.Run(ctx, raw(`{"path":"a.go","symbol":"a","new_source":"c"}`))
			},
		} {
			if _, err := run(); err == nil || !strings.Contains(err.Error(), "malformed utf-16") {
				t.Errorf("%s, %s: err = %v, want a refusal", name, tool, err)
			}
		}
		for _, n := range []string{"a.txt", "a.go"} {
			if got := read(t, root, n); got != orig {
				t.Fatalf("%s: %s = %q, want it untouched", name, n, got)
			}
		}
		// Replacing or deleting the file whole loses nothing by surprise.
		if _, err := runPatch(t, root, "*** Begin Patch\n*** Delete File: a.txt\n*** End Patch"); err != nil {
			t.Errorf("%s: delete: %v", name, err)
		}
	}
}

// A stray \r before a CRLF is kept, not folded into the line ending.
func TestEditKeepsADoubledCarriageReturn(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "one\r\r\ntwo\r\n")
	if _, err := (EditFile{Root: root}).Run(context.Background(), editIn("a.txt", "two", "2")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "a.txt"); got != "one\r\r\n2\r\n" {
		t.Fatalf("file = %q", got)
	}
}
