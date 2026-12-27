package tool

import (
	"bytes"
	"compress/zlib"
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func flated(t *testing.T, s string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func flateObj(t *testing.T, s string) string {
	t.Helper()
	z := flated(t, s)
	return "1 0 obj << /Filter /FlateDecode /Length " + strconv.Itoa(len(z)) + " >>\nstream\n" + z + "\nendstream\nendobj\n"
}

// Without pdftotext a PDF was read by looking for brackets in its bytes, which
// finds nothing in one whose pages are compressed, as nearly all are.
func TestPDFWithoutPdftotext(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := exec.LookPath("pdftotext"); err == nil {
		t.Skip("pdftotext is still found")
	}
	content := `BT /F1 12 Tf 72 720 Td (Hello \(PDF\) world) Tj T* [(Second) -300 (line)] TJ (caf\351) ' ET`
	for name, body := range map[string]string{
		"flate": flateObj(t, content),
		"plain": "1 0 obj << /Length 80 >>\nstream\n" + content + "\nendstream\nendobj\n",
	} {
		text, ok := extractReadable(context.Background(), "doc.pdf", []byte("%PDF-1.4\n"+body))
		for _, want := range []string{"Hello (PDF) world", "Second line", "café", "without pdftotext"} {
			if !ok || !strings.Contains(text, want) {
				t.Errorf("%s: no %q in %q", name, want, text)
			}
		}
	}
	// A page of glyph numbers, which only the font can turn into letters.
	glyphs := flateObj(t, "BT /F1 12 Tf <00030011000200150004> Tj ET")
	for name, body := range map[string]string{"scan": "1 0 obj << /Subtype /Image >>\nstream\n\xff\xd8\xff\nendstream\n", "glyph numbers": glyphs, "cut off": glyphs[:len(glyphs)/2]} {
		text, ok := extractReadable(context.Background(), "doc.pdf", []byte("%PDF-1.4\n"+body))
		if !ok || !strings.Contains(text, "install pdftotext") {
			t.Errorf("%s: %q", name, text)
		}
	}
}

// Many small streams that each inflate to the limit must not add up to
// gigabytes of text.
func TestPDFThatInflatesToTooMuch(t *testing.T) {
	bomb := flateObj(t, "BT ("+strings.Repeat("a", 15<<20)+") Tj ET")
	data := []byte("%PDF-1.4\n" + strings.Repeat(bomb, 40))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, err := pdfText(data)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 1024 {
		t.Errorf("a %d KB file allocated %d MB", len(data)>>10, got)
	}
	if !strings.Contains(text, "the rest of the PDF is not extracted") {
		t.Error("the text is cut without saying so")
	}
}

// Nor may many small tokens: a stream of names took 1.2 GB from a 16 KB file.
func TestPDFOfManySmallTokens(t *testing.T) {
	for name, unit := range map[string]string{"names": "/", "numbers": "1 ", "strings": "()", "shown": "(a)Tj ", "lines": "(a)'"} {
		data := []byte("%PDF-1.4\n" + flateObj(t, "BT (first) Tj "+strings.Repeat(unit, (15<<20)/len(unit))+" ET"))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		text, err := pdfText(data)
		runtime.ReadMemStats(&after)
		if err != nil || !strings.Contains(text, "first") {
			t.Errorf("%s: %v %.40q", name, err, text)
		}
		if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 256 {
			t.Errorf("%s: a %d KB file allocated %d MB", name, len(data)>>10, got)
		}
	}
}

func FuzzPDFText(f *testing.F) {
	f.Add([]byte("%PDF-1.4\n1 0 obj << >>\nstream\nBT (a\\(b\\051) Tj [<41>-300(c)]TJ ET\nendstream"))
	f.Add([]byte("%PDF-stream\nBT(\\"))
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = pdfText(data) })
}
