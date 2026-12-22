package tool

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestExtractReadableDescribesPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	text, ok := extractReadable(context.Background(), "shot.png", buf.Bytes())
	if !ok || !strings.Contains(text, "8x4") || !strings.Contains(text, "png") {
		t.Fatalf("got %q ok=%v", text, ok)
	}
}

func TestExtractReadablePDFFallback(t *testing.T) {
	data := []byte("%PDF-1.4\n(hello world)\n")
	text, ok := extractReadable(context.Background(), "doc.pdf", data)
	if !ok {
		t.Fatal("expected extraction")
	}
	if !strings.Contains(text, "hello") && !strings.Contains(text, "pdf") {
		t.Fatalf("got %q", text)
	}
}

// deck is a .pptx holding the given slides.
func deck(t *testing.T, slides ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, xml := range slides {
		w, err := zw.Create("ppt/slides/slide" + string(rune('1'+i)) + ".xml")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(xml)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A small file can unpack to gigabytes, in one slide or spread over many.
func TestPPTXReadsABoundedAmountOfSlideXML(t *testing.T) {
	pad := func(n int) string { return strings.Repeat(" ", n) }
	for name, data := range map[string][]byte{
		"one slide": deck(t, "<s><a>start</a>"+pad(maxSlideXML)+"<b>finish</b></s>"),
		"many slides": deck(t, "<s><a>start</a>"+pad(maxSlideXML/2)+"</s>",
			"<s>"+pad(maxSlideXML/2)+"</s>", "<s><b>finish</b></s>"),
	} {
		text, ok := extractReadable(context.Background(), "x.pptx", data)
		if !ok || !strings.Contains(text, "start") || strings.Contains(text, "finish") || !strings.Contains(text, "the rest was not read") {
			t.Errorf("%s (%d bytes packed): ok=%v text=%q, want only the start and a note", name, len(data), ok, text)
		}
	}
	text, ok := extractReadable(context.Background(), "x.pptx", deck(t, "<s><a>one</a></s>", "<s><a>two</a></s>"))
	if !ok || text != "one\n\ntwo" {
		t.Errorf("an ordinary deck = %q, %v", text, ok)
	}
}
