package tool

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Unicode-escape recovery for edit: the model wrote "你好" where the
// file holds the literal characters (or the reverse). Idea from qwengo 6d94c17, ported from qwen-code
// (#17096, #17152). It only fires when exactly one spelling occurs in the file,
// the matched slice is uniformly escaped or uniformly literal, and no match
// would cut through an existing escape sequence.

const (
	noteUnicodeEscape = "(Unicode escapes recovered: old_string matched the file's other spelling; new_string was rewritten into the file's style)"
	// maxUnicodeRecoveryUnits bounds the decoded old_string, in UTF-16 code units.
	maxUnicodeRecoveryUnits = 256
)

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func hexRun(s string, i, n int) bool {
	if i+n > len(s) {
		return false
	}
	for k := 0; k < n; k++ {
		if !isHex(s[i+k]) {
			return false
		}
	}
	return true
}

func leftPad4(s string) string { return strings.Repeat("0", max(0, 4-len(s))) + s }

// utf16Units returns the UTF-16 code units of s.
func utf16Units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// decodeUnicodeEscapes turns \uXXXX (non-ASCII values only) into characters,
// leaving "\\" pairs alone. ok is false if a lone surrogate results.
func decodeUnicodeEscapes(s string) (string, bool) {
	var units []uint16
	for i := 0; i < len(s); {
		if s[i] == '\\' {
			if i+1 < len(s) && s[i+1] == '\\' {
				units = append(units, '\\', '\\')
				i += 2
				continue
			}
			if i+1 < len(s) && s[i+1] == 'u' && hexRun(s, i+2, 4) {
				code, _ := strconv.ParseUint(s[i+2:i+6], 16, 16)
				if code >= 128 {
					units = append(units, uint16(code))
				} else {
					units = append(units, utf16Units(s[i:i+6])...)
				}
				i += 6
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		units = append(units, utf16.Encode([]rune{r})...)
		i += size
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case u >= 0xD800 && u < 0xDC00:
			if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
				return "", false
			}
			i++
		case u >= 0xDC00 && u <= 0xDFFF:
			return "", false
		}
	}
	return string(utf16.Decode(units)), true
}

// splitsEscapeSequence reports whether offset falls inside an escape sequence
// (\uXXXX, \u{...}, \xHH or a two-character backslash escape) in text.
func splitsEscapeSequence(text string, offset int) bool {
	for start := max(0, offset-9); start < offset; start++ {
		if text[start] != '\\' {
			continue
		}
		runStart := start
		for runStart > 0 && text[runStart-1] == '\\' {
			runStart--
		}
		if (start-runStart)%2 == 1 {
			continue
		}
		w := text[start:min(len(text), start+10)]
		n := 0
		if len(w) > 2 && w[1] == 'u' && w[2] == '{' {
			if c := strings.IndexByte(w, '}'); c >= 4 && c <= 9 && hexRun(w, 3, c-3) {
				n = c + 1
			}
		}
		if n == 0 && len(w) >= 6 && w[1] == 'u' && hexRun(w, 2, 4) {
			n = 6
		}
		if n == 0 && len(w) >= 4 && w[1] == 'x' && hexRun(w, 2, 2) {
			n = 4
		}
		if n == 0 && len(w) >= 2 {
			_, size := utf8.DecodeRuneInString(w[1:])
			n = 1 + size
		}
		if offset < start+n {
			return true
		}
	}
	return false
}

// escapeAlt is one pattern element: a literal and, for non-ASCII, its escape
// spelling as UTF-16 units.
type escapeAlt struct {
	lit   string
	esc   []uint16
	ascii bool
}

func buildUnicodePattern(decoded string) []escapeAlt {
	var out []escapeAlt
	for _, r := range decoded {
		if r < 128 {
			out = append(out, escapeAlt{lit: string(r), ascii: true})
			continue
		}
		out = append(out, escapeAlt{lit: string(r), esc: utf16.Encode([]rune{r})})
	}
	return out
}

// matchAt tries the pattern at pos and returns the end offset.
func matchAt(file string, pos int, pat []escapeAlt) (int, bool) {
	for _, p := range pat {
		if strings.HasPrefix(file[pos:], p.lit) {
			pos += len(p.lit)
			continue
		}
		if p.ascii {
			return 0, false
		}
		for _, u := range p.esc {
			if pos > 0 && file[pos-1] == '\\' {
				return 0, false
			}
			want := "\\u" + leftPad4(strconv.FormatUint(uint64(u), 16))
			if pos+6 > len(file) || !strings.EqualFold(file[pos:pos+6], want) {
				return 0, false
			}
			pos += 6
		}
	}
	return pos, true
}

// recoverUnicodeEscapes returns the canonical file slice for old and new
// rewritten into the file's spelling. ok is false when recovery is unsafe.
func recoverUnicodeEscapes(file, old, new string) (canonOld, canonNew string, ok bool) {
	decoded, dok := decodeUnicodeEscapes(old)
	if !dok || len(utf16Units(decoded)) > maxUnicodeRecoveryUnits {
		return "", "", false
	}
	nonASCII := false
	for _, r := range decoded {
		if r >= 128 {
			nonASCII = true
			break
		}
	}
	if !nonASCII {
		return "", "", false
	}
	if decoded == old && !strings.Contains(file, "\\u") {
		return "", "", false
	}
	pat := buildUnicodePattern(decoded)

	trailing := 0
	for i := len(new) - 1; i >= 0 && new[i] == '\\'; i-- {
		trailing++
	}
	trailingBackslash := trailing%2 == 1

	canonical, have, searchFrom := "", false, 0
	for pos := 0; pos < len(file); {
		end, m := matchAt(file, pos, pat)
		if !m {
			pos++
			continue
		}
		if splitsEscapeSequence(file, pos) || splitsEscapeSequence(file, end) ||
			(trailingBackslash && end < len(file)) {
			return "", "", false
		}
		slice := file[pos:end]
		if have && canonical != slice {
			return "", "", false
		}
		canonical, have = slice, true
		// Literal replacement must hit exactly the same positions.
		idx := strings.Index(file[searchFrom:], canonical)
		if idx < 0 || searchFrom+idx != pos {
			return "", "", false
		}
		searchFrom = end
		pos = end
	}
	if !have || strings.Contains(file[searchFrom:], canonical) {
		return "", "", false
	}

	// Escapes present in the canonical slice (non-ASCII values only).
	var escapes []string
	for i := 0; i < len(canonical); {
		if canonical[i] == '\\' {
			if i+1 < len(canonical) && canonical[i+1] == '\\' {
				i += 2
				continue
			}
			if i+1 < len(canonical) && canonical[i+1] == 'u' && hexRun(canonical, i+2, 4) {
				if c, _ := strconv.ParseUint(canonical[i+2:i+6], 16, 16); c >= 128 {
					escapes = append(escapes, canonical[i:i+6])
				}
				i += 6
				continue
			}
		}
		i++
	}
	if len(escapes) == 0 {
		if d, ok := decodeUnicodeEscapes(new); ok {
			new = d
		}
		return canonical, new, true
	}
	for _, r := range canonical {
		if r >= 128 {
			return "", "", false // mixed spelling
		}
	}
	// An odd backslash run right before a non-ASCII char would fuse with it.
	run := 0
	for _, r := range new {
		if r == '\\' {
			run++
			continue
		}
		if r >= 128 && run%2 == 1 {
			return "", "", false
		}
		run = 0
	}

	byUnit := map[uint16]string{}
	upper, lower := 0, 0
	for _, e := range escapes {
		c, _ := strconv.ParseUint(e[2:], 16, 16)
		byUnit[uint16(c)] = e
		for _, d := range e[2:] {
			if d >= 'A' && d <= 'F' {
				upper++
			} else if d >= 'a' && d <= 'f' {
				lower++
			}
		}
	}
	var b strings.Builder
	for _, r := range new {
		if r < 128 {
			b.WriteRune(r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			if e, ok := byUnit[u]; ok {
				b.WriteString(e)
				continue
			}
			hex := leftPad4(strconv.FormatUint(uint64(u), 16))
			if upper > lower {
				hex = strings.ToUpper(hex)
			}
			b.WriteString("\\u" + hex)
		}
	}
	return canonical, b.String(), true
}
