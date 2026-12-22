package textfmt

import "testing"

func TestReveal(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext\n":   "plain\ttext\n",
		"مرحبا 你好":        "مرحبا 你好",
		"a\r\nb\r\n":      "a\nb\n", // a line ending is not a hidden character
		"rm x #\rls":      "rm x #␍ls",
		"ab\b\bcd\x7f":    "ab␈␈cd␡",
		"\x1b[8mhid":      "␛[8mhid",
		"x\u009b2Jy":      "x<U+009B>2Jy",
		"raw\x9b2J":       "raw<9B>2J",
		"a\u202eb\u2069c": "a<U+202E>b<U+2069>c",
	} {
		if got := Reveal(in); got != want {
			t.Errorf("Reveal(%q) = %q, want %q", in, got, want)
		}
	}
}
