package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file named in quoted output is not one the user asked to attach.
func TestMentionsInQuotesAttachNothing(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"mine.txt", "secret.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("body of "+n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	abs := filepath.Join(dir, "secret.txt")
	for name, text := range map[string]string{
		"fence":        "see @mine.txt\n```\nlog @secret.txt and @" + abs + "\n```\n",
		"tildes":       "~~~ sh\n@secret.txt\n~~~\n@mine.txt",
		"long fence":   "````diff\n```\n@secret.txt\n```\n````\n@mine.txt",
		"info string":  "```diff\n+ @secret.txt\n```\nfix @mine.txt",
		"quoted reply": "> read @secret.txt\n\n@mine.txt",
		"two fences":   "```\n@secret.txt\n```\n@mine.txt\n```\n@secret.txt\n```",
		"crlf":         "```\r\n@secret.txt\r\n```\r\n@mine.txt",
	} {
		out, atts := ExpandMentions(dir, text)
		if len(atts) != 1 || atts[0].Path != "mine.txt" || strings.Contains(out, "body of secret") {
			t.Errorf("%s: attached %v", name, Paths(atts))
		}
		if !strings.HasPrefix(out, text) {
			t.Errorf("%s: the text itself changed", name)
		}
	}
	// Not quotes: the user's own words still attach.
	for name, text := range map[string]string{
		"never closed":  "```\n@mine.txt",
		"inline code":   "```x``` then @mine.txt",
		"a > b":         "if a > b see @mine.txt",
		"after a fence": "```\ncode\n```\n@mine.txt",
	} {
		if _, atts := ExpandMentions(dir, text); len(atts) != 1 {
			t.Errorf("%s: attached %v", name, Paths(atts))
		}
	}
}
