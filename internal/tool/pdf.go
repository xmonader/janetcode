package tool

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// maxPDFInflated is how much compressed content one PDF may unpack to.
const maxPDFInflated = 32 << 20

// pdfText takes the text out of a PDF that has a text layer. It reads the
// content streams itself, including Flate-compressed ones, and understands
// Tj, TJ, ' and " operators. It cannot read text drawn as images, and fonts
// with custom encodings without a simple character map may come out wrong.
func pdfText(data []byte) (string, error) {
	head := data[:min(len(data), 1024)]
	if !bytes.Contains(head, []byte("%PDF-")) {
		return "", errors.New("not a PDF")
	}
	var out strings.Builder
	// A few kilobytes can inflate to megabytes, stream after stream, so the
	// whole file has one allowance.
	left, cut := int64(maxPDFInflated), false
	for i := 0; i < len(data); {
		j := bytes.Index(data[i:], []byte("stream"))
		if j < 0 {
			break
		}
		at := i + j
		// A stream keyword sits after the dictionary and endstream has no
		// keyword of its own to be mistaken for one.
		if at > 0 && isPDFWordByte(data[at-1]) {
			i = at + 6
			continue
		}
		start := at + 6
		switch {
		case bytes.HasPrefix(data[start:], []byte("\r\n")):
			start += 2
		case bytes.HasPrefix(data[start:], []byte("\n")):
			start++
		case bytes.HasPrefix(data[start:], []byte("\r")):
			start++
		default:
			i = at + 6
			continue
		}
		endRel := bytes.Index(data[start:], []byte("endstream"))
		if endRel < 0 {
			break
		}
		raw := data[start : start+endRel]
		raw = bytes.TrimSuffix(raw, []byte("\r\n"))
		raw = bytes.TrimSuffix(raw, []byte("\n"))
		raw = bytes.TrimSuffix(raw, []byte("\r"))
		// This stream's dictionary only: the object before it may be
		// compressed when this one is not.
		dict := data[max(0, at-2048):at]
		dict = dict[max(0, bytes.LastIndex(dict, []byte("obj"))):]
		content := raw
		if bytes.Contains(dict, []byte("/FlateDecode")) {
			// The data ends where zlib says it does: its last bytes may look
			// like the end of line that was trimmed from raw.
			zr, err := zlib.NewReader(bytes.NewReader(data[start : start+endRel]))
			if err == nil {
				plain, rerr := io.ReadAll(io.LimitReader(zr, min(left, 16<<20)))
				zr.Close()
				left -= int64(len(plain))
				if rerr == nil {
					content = plain
				} else {
					content = nil
				}
			} else {
				content = nil
			}
		}
		if len(content) > 0 && looksLikeContent(content) {
			extractContent(content, &out)
		}
		if left <= 0 || out.Len() >= maxPDFText {
			cut = true
			break
		}
		i = start + endRel + len("endstream")
	}
	text := cleanPDFText(out.String())
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the PDF has no text layer (it may be scanned images)")
	}
	if cut {
		text += "[the rest of the PDF is not extracted: there is too much of it]\n"
	}
	return text, nil
}

// maxPDFText is where extraction stops: far more than a reader is shown.
const maxPDFText = 1 << 20

// readsAsText reports whether what came out of the fonts is letters. Glyph
// numbers read as characters are mostly not.
func readsAsText(s string) bool {
	ok, n := 0, 0
	for _, r := range s {
		n++
		if r == '\n' || unicode.IsPrint(r) {
			ok++
		}
	}
	return n > 0 && ok*4 >= n*3
}

func isPDFWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func looksLikeContent(b []byte) bool {
	return bytes.Contains(b, []byte("BT")) || bytes.Contains(b, []byte("Tj")) || bytes.Contains(b, []byte("TJ"))
}

// extractContent walks one content stream and keeps the strings shown by the
// text operators. A number in a TJ array that moves the pen left by a wide
// gap becomes a space.
func extractContent(c []byte, out *strings.Builder) {
	// line is the text of the operands read since the last operator, kept as
	// text and not as a list: a stream can hold millions of them.
	var line []byte
	newline := func() {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
	}
	show := func() {
		out.Write(line)
		line = line[:0]
	}
	for i := 0; i < len(c) && out.Len() < maxPDFText; {
		ch := c[i]
		switch {
		case ch == '%': // comment
			for i < len(c) && c[i] != '\n' && c[i] != '\r' {
				i++
			}
		case ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f' || ch == 0:
			i++
		case ch == '(':
			s, next := pdfString(c, i)
			line = append(line, s...)
			i = next
		case ch == '<' && !bytes.HasPrefix(c[i:], []byte("<<")):
			j := bytes.IndexByte(c[i+1:], '>')
			if j < 0 {
				return
			}
			h := c[i+1 : i+1+j]
			line = append(line, pdfHex(h)...)
			i += j + 2
		case ch == '<' && bytes.HasPrefix(c[i:], []byte("<<")):
			end := bytes.Index(c[i+2:], []byte(">>"))
			if end < 0 {
				return
			}
			i += end + 4
			line = line[:0]
		case strings.IndexByte("[]{})", ch) >= 0:
			i++
		case ch >= '0' && ch <= '9' || ch == '-' || ch == '+' || ch == '.':
			j := i
			for j < len(c) {
				if c[j] >= '0' && c[j] <= '9' || c[j] == '-' || c[j] == '+' || c[j] == '.' {
					j++
				} else {
					break
				}
			}
			if j-i > 3 && j-i < 32 { // -180 or lower: a gap
				if v, err := strconv.ParseFloat(string(c[i:j]), 64); err == nil && v <= -180 {
					line = append(line, ' ')
				}
			}
			i = j
		case ch == '/': // a name, such as /F1 in Tf
			j := i + 1
			for j < len(c) && !isPDFDelim(c[j]) {
				j++
			}
			i = j
		case ch == '\'' || ch == '"':
			newline()
			show()
			i++
		case isPDFWordByte(ch):
			j := i
			for j < len(c) && isPDFWordByte(c[j]) {
				j++
			}
			op := string(c[i:j])
			switch op {
			case "Tj", "TJ":
				show()
			case "Td", "TD", "Tm", "BT", "ET", "T": // T is what is left of T*
				newline()
				line = line[:0]
			default:
				line = line[:0]
			}
			i = j
		default:
			i++
		}
	}
}

func isPDFDelim(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', 0, '/', '[', ']', '<', '>', '(', ')', '%', '{', '}':
		return true
	}
	return false
}

// pdfString reads a (literal) string, starting at the open bracket, with
// escapes and nested brackets.
func pdfString(c []byte, i int) (string, int) {
	var b bytes.Buffer
	depth := 0
	for i++; i < len(c); i++ {
		ch := c[i]
		switch ch {
		case '(':
			depth++
			b.WriteByte(ch)
		case ')':
			if depth == 0 {
				return decodePDFString(b.Bytes()), i + 1
			}
			depth--
			b.WriteByte(ch)
		case '\\':
			if i++; i >= len(c) {
				return decodePDFString(b.Bytes()), i
			}
			switch e := c[i]; e {
			case 'n', 'r', 't', 'b', 'f', '(', ')', '\\':
				b.WriteByte(map[byte]byte{'n': '\n', 'r': '\r', 't': '\t', 'b': '\b', 'f': '\f', '(': '(', ')': ')', '\\': '\\'}[e])
			case '\r', '\n':
				if e == '\r' && i+1 < len(c) && c[i+1] == '\n' {
					i++
				}
			case '0', '1', '2', '3', '4', '5', '6', '7':
				v := int(e - '0')
				for k := 0; k < 2 && i+1 < len(c) && c[i+1] >= '0' && c[i+1] <= '7'; k++ {
					i++
					v = v*8 + int(c[i]-'0')
				}
				b.WriteByte(byte(v))
			default:
				b.WriteByte(e)
			}
		default:
			b.WriteByte(ch)
		}
	}
	return decodePDFString(b.Bytes()), i
}

func pdfHex(s []byte) string {
	var b bytes.Buffer
	var hi = -1
	for _, ch := range s {
		v := -1
		switch {
		case ch >= '0' && ch <= '9':
			v = int(ch - '0')
		case ch >= 'a' && ch <= 'f':
			v = int(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			v = int(ch-'A') + 10
		}
		if v < 0 {
			continue
		}
		if hi < 0 {
			hi = v
		} else {
			b.WriteByte(byte(hi<<4 | v))
			hi = -1
		}
	}
	if hi >= 0 {
		b.WriteByte(byte(hi << 4))
	}
	return decodePDFString(b.Bytes())
}

func decodePDFString(b []byte) string {
	if len(b) >= 2 && b[0] == 0xfe && b[1] == 0xff {
		u := make([]uint16, 0, (len(b)-2)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return string(utf16.Decode(u))
	}
	if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
		u := make([]uint16, 0, (len(b)-2)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
		}
		return string(utf16.Decode(u))
	}
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c == '\n' || c == '\r':
			sb.WriteByte(' ')
		case c >= 32 && c < 127:
			sb.WriteByte(c)
		case c >= 128:
			sb.WriteRune(rune(c))
		}
	}
	return sb.String()
}

func cleanPDFText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		// Some content streams write one glyph at a time with no spaces; do
		// not let that make lines wider than any terminal.
		if utf8.RuneCountInString(line) > 4000 {
			line = string([]rune(line)[:4000]) + " […]"
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}
