// Package textfmt holds small text-formatting helpers shared across the
// CLI, TUI, web UI and agent packages: pluralizing counts, shortening
// paths, durations, ages, byte counts and token counts for status lines,
// and clipping or flattening strings for display. It imports only the
// standard library.
package textfmt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Plural renders n with word, pluralized with a trailing "s" unless n is 1.
func Plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// RelTo renders p relative to cwd when that stays within cwd; otherwise it
// returns p unchanged. The relative path has forward slashes on every
// system, as git, patches and permission rules write it.
func RelTo(cwd, p string) string {
	if cwd == "" || !Rooted(p) {
		return p
	}
	if r, err := filepath.Rel(cwd, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return p
}

// Rooted is filepath.IsAbs, and on Windows also a path from the root with
// no drive: that is how the files of a Linux host are named there.
func Rooted(p string) bool {
	return filepath.IsAbs(p) || strings.HasPrefix(filepath.ToSlash(p), "/")
}

// Tilde writes the home directory at the start of p as ~. Home counts as
// a whole component only: /home/ann is not the home of /home/anna, which
// was shown as "~a".
func Tilde(p string) string {
	home, err := os.UserHomeDir()
	home = strings.TrimRight(filepath.ToSlash(home), "/")
	if err != nil || home == "" {
		return p
	}
	rest, ok := strings.CutPrefix(filepath.ToSlash(p), home)
	if !ok || rest != "" && rest[0] != '/' {
		return p
	}
	return "~" + rest
}

// Tokens renders a token count compactly: "12k", "1.5k", "2.3M".
func Tokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// Duration renders d compactly: "<1ms", "420ms", "1.5s", or the rounded
// Go duration string once it reaches a minute.
func Duration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return d.Round(time.Second).String()
	}
}

// Age renders d as a coarse age: minutes, then hours, then days.
func Age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// Bytes renders a byte count compactly: "512B", "1.5KB", "2.0MB".
func Bytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}

// Clip shortens s to at most n runes, marking a cut with a trailing "…".
// It never splits a multi-byte rune. n<=0 clips to nothing.
func Clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// FirstLine returns the text up to the first newline, clipped to at most
// max runes with "…" when max > 0. max<=0 means no cap.
func FirstLine(s string, max int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if max <= 0 {
		return s
	}
	return Clip(s, max)
}

// ClipBytes shortens s to at most max bytes, never splitting a multi-byte
// UTF-8 character. When the string is clipped a trailing "…" is appended;
// the result is always valid UTF-8 and at most max bytes long.
func ClipBytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	const ellipsis = "…"
	if max < len(ellipsis) {
		// No room for the ellipsis: keep what fits, still whole runes.
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	cut := max - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}

// CutBytes shortens s to at most max bytes without splitting a multi-byte
// UTF-8 character and without adding a marker of its own. It is ClipBytes
// for the callers that append their own note about the cut ("… truncated,
// N bytes total"), which would otherwise be preceded by half a rune.
func CutBytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// TailBytes keeps at most max bytes of the *end* of s, never splitting a
// multi-byte UTF-8 character, with a leading "…" when anything was cut.
// It is ClipBytes from the other end: the shape wanted for the tail of a
// command's output or a stderr excerpt, where what went wrong is at the
// bottom. Slicing s[len(s)-max:] by hand — which three callers did — can
// land inside a rune and put a replacement character in a report.
func TailBytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	const ellipsis = "…"
	keep := max
	if max > len(ellipsis) {
		keep = max - len(ellipsis)
	}
	cut := len(s) - keep
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	if max <= len(ellipsis) {
		return s[cut:]
	}
	return ellipsis + s[cut:]
}

// OneLine flattens s to a single line by replacing newlines with spaces
// and trimming the result.
func OneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

// Squash collapses every run of whitespace in s, newlines included, to a
// single space and trims both ends.
func Squash(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// SplitCSV splits a comma-separated list, trimming each item and dropping
// empty ones; nil when nothing is left.
func SplitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// HeadingLine takes the first line of s, strips any leading Markdown
// heading markers ("#" and spaces), and clips the result to at most max
// runes (see Clip). max<=0 means no cap.
func HeadingLine(s string, max int) string {
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(strings.TrimLeft(line, "# "))
	if max <= 0 {
		return line
	}
	return Clip(line, max)
}

// MaxOutput is the hard cap on what a tool returns, in bytes. The agent
// archives anything over its inline limit, so this only bounds memory.
const MaxOutput = 256 * 1024

// Truncate clips s to about MaxOutput bytes, keeping the head and the tail
// with a marker in between: the failure in a long test run is at the end.
func Truncate(s string) string {
	return TruncateTo(s, MaxOutput)
}

// TruncateTo is Truncate with an explicit byte budget.
func TruncateTo(s string, max int) string {
	if len(s) <= max {
		return s
	}
	head, tail := max*2/3, max/3
	// Cut on line boundaries where possible so no line is left half-shown.
	if i := strings.LastIndexByte(s[:head], '\n'); i > head/2 {
		head = i
	}
	if i := strings.IndexByte(s[len(s)-tail:], '\n'); i >= 0 && i < tail/2 {
		tail -= i + 1
	}
	// Neither end may split a rune: the result goes to a provider, and
	// half a character is not text.
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail > 0 && !utf8.RuneStart(s[len(s)-tail]) {
		tail--
	}
	return s[:head] + fmt.Sprintf("\n... [%d bytes"+omittedMark, len(s)-head-tail) + s[len(s)-tail:]
}

const omittedMark = " omitted; the output continues] ...\n"

// Truncated reports whether TruncateTo took something out of s.
func Truncated(s string) bool { return strings.Contains(s, omittedMark) }

// PunctuationOnly reports whether s holds nothing but punctuation and
// space — the bare "." some models emit between tool calls. Symbols such
// as emoji are content, not punctuation.
func PunctuationOnly(s string) bool {
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
