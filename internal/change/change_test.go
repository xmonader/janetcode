package change

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/diff"
)

// Reverting a change to the last line of a file that had no final newline
// joined that line to whatever had been added after it since.
func TestRevertKeepsLinesApartWithoutAFinalNewline(t *testing.T) {
	for _, c := range []struct{ name, before, after, now, want string }{
		{"line added after", "a\nb", "a\nB\n", "a\nB\nmine\n", "a\nb\nmine\n"},
		{"crlf", "a\r\nb", "a\r\nB\r\n", "a\r\nB\r\nmine\r\n", "a\r\nb\r\nmine\r\n"},
		{"only the newline was added", "a\nb", "a\nb\n", "a\nb\nmine", "a\nb\nmine"},
		{"the file was emptied", "a\nb", "", "mine\n", "a\nb\nmine\n"},
		{"nothing added", "a\nb", "a\nB\n", "a\nB\n", "a\nb"},
	} {
		got, ok, _ := Revert(diff.SplitLinesKeepEOL(c.now), Change{Existed: true, Before: []byte(c.before), After: []byte(c.after)})
		if s := strings.Join(got, ""); !ok || s != c.want {
			t.Errorf("%s: reverted to %q (ok %v), want %q", c.name, s, ok, c.want)
		}
	}
}
