package tool

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os/exec"
	"strings"

	"github.com/xmonader/janetcode/internal/textfmt"
)

func extractReadable(ctx context.Context, path string, data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF")):
		return extractPDF(ctx, path, data)
	case isZip(data) && strings.HasSuffix(strings.ToLower(path), ".pptx"):
		text, err := extractPPTX(data)
		if err != nil {
			return "", false
		}
		return text, true
	default:
		if cfg, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			return fmt.Sprintf("(image %s %dx%d, %d bytes; not inlined as text — attach with @%s if the model should see it)", format, cfg.Width, cfg.Height, len(data), path), true
		}
	}
	return "", false
}

func isZip(data []byte) bool {
	return len(data) >= 4 && data[0] == 'P' && data[1] == 'K'
}

func extractPDF(ctx context.Context, path string, data []byte) (string, bool) {
	cmd := exec.CommandContext(ctx, "pdftotext", "-layout", "-nopgbrk", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		// Not installed, or it could not read the file.
		text, perr := pdfText(data)
		if perr != nil || !readsAsText(text) {
			why := "its fonts need pdftotext"
			if perr != nil {
				why = perr.Error()
			}
			return fmt.Sprintf("(pdf %d bytes, no text extracted: %s; install pdftotext to extract text from %s)", len(data), why, path), true
		}
		return textfmt.TruncateTo("(extracted without pdftotext: columns and unusual fonts may come out wrong)\n"+text, 32_000), true
	}
	return textfmt.TruncateTo(string(out), 32_000), true
}

// maxSlideXML is how much unpacked slide XML is read from one deck. The file
// says nothing trustworthy about its unpacked size, and a few hundred
// kilobytes can hold gigabytes.
const maxSlideXML = 16 << 20

func extractPPTX(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var slides []string
	left := int64(maxSlideXML)
	cut := false
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "ppt/slides/slide") || !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(rc, left+1))
		rc.Close()
		if cut = int64(len(body)) > left; cut {
			body = body[:left]
		}
		left -= int64(len(body))
		slides = append(slides, stripXMLText(body))
		if cut {
			break
		}
	}
	if len(slides) == 0 {
		return "", fmt.Errorf("no slides")
	}
	text := textfmt.TruncateTo(strings.Join(slides, "\n\n"), 32_000)
	if cut {
		text += fmt.Sprintf("\n[the slides unpack to more than %d MiB; the rest was not read]", maxSlideXML>>20)
	}
	return text, nil
}

func stripXMLText(raw []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if ch, ok := tok.(xml.CharData); ok {
			s := strings.TrimSpace(string(ch))
			if s != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(s)
			}
		}
	}
	return b.String()
}
