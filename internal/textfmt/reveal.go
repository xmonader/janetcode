package textfmt

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Reveal writes out the characters of s that a terminal would obey or
// drop rather than show: a C0 control as its control picture (␍ for a
// carriage return, ␛ for an escape), a C1 control or a bidi control by its
// number. Tabs, newlines and CRLF line endings are left alone (the last
// becomes a newline).
//
// It is for text a person is asked to approve. Display plays such
// characters out, which is right for a progress bar in a command's output
// and wrong for a command that has not run: "rm -rf ~ #\rls" played out
// reads "ls".
func Reveal(s string) string {
	hidden := false
	for i := 0; i < len(s) && !hidden; {
		r, size := utf8.DecodeRuneInString(s[i:])
		hidden = r == '\r' || shownAs(r, s[i]) != ""
		i += size
	}
	if !hidden {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if as := shownAs(r, s[i]); as != "" {
			b.WriteString(as)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// shownAs is what Reveal writes for the rune r, whose first byte is c, or
// "" for one that shows itself.
func shownAs(r rune, c byte) string {
	switch {
	case r == '\t' || r == '\n':
		return ""
	case r < 0x20:
		return string('␀' + r)
	case r == 0x7f:
		return "␡"
	case r >= 0x80 && r <= 0x9f, BidiControl(r):
		return fmt.Sprintf("<U+%04X>", r)
	case r == utf8.RuneError && c >= 0x80 && c <= 0x9f:
		return fmt.Sprintf("<%02X>", c) // a raw C1 byte, not UTF-8
	}
	return ""
}

// BidiControl reports a character that changes the order text around it is
// drawn in: the embeddings, overrides and isolates, and the marks. Letters
// of a right-to-left script are not among them.
func BidiControl(r rune) bool {
	return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 ||
		r == 0x200e || r == 0x200f || r == 0x061c
}
