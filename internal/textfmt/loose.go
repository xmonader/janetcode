package textfmt

import (
	"slices"
	"strings"
	"unicode"
)

// Lower lowercases rune by rune, so a position in the result is the same
// position in s.
func Lower(s string) []rune {
	r := []rune(s)
	for i := range r {
		r[i] = unicode.ToLower(r[i])
	}
	return r
}

// InOrder finds the letters of q in s, in order, taking the earliest of
// each; nil when they are not all there.
func InOrder(s, q []rune) []int {
	hits := make([]int, 0, len(q))
	for i := 0; i < len(s) && len(hits) < len(q); i++ {
		if s[i] == q[len(hits)] {
			hits = append(hits, i)
		}
	}
	if len(hits) < len(q) {
		return nil
	}
	return hits
}

// Loose finds a typed word in text, forgivingly, for when the word as
// written is nowhere: its letters in order within one space-separated
// word of text ("cldsnt" in "claude-sonnet"), or one slip in a stretch of
// it ("sonet", "sonnte"). Both arguments are lowercased (see Lower). The
// cost is 0 for the word as written and grows with the distance from it;
// hits are the positions in text that matched.
func Loose(text, word []rune) (cost int, hits []int, ok bool) {
	n := len(word)
	if n == 0 {
		return 0, nil, true
	}
	if at := strings.Index(string(text), string(word)); at >= 0 {
		start := len([]rune(string(text)[:at]))
		return 0, span(start, n), true
	}
	take := func(c int, h []int) {
		if !ok || c < cost {
			cost, hits, ok = c, h, true
		}
	}
	for start := 0; start < len(text); start++ {
		end := start
		for end < len(text) && text[end] != ' ' {
			end++
		}
		tok := text[start:end]
		// Two letters in order, or one slip in three, would match anything.
		for i := 0; n >= 3 && i < len(tok); i++ {
			if tok[i] != word[0] || i > 0 && unicode.IsLetter(tok[i-1]) {
				continue
			}
			h := InOrder(tok[i:], word)
			if h == nil || h[n-1] >= 3*n {
				continue
			}
			for k := range h {
				h[k] += start + i
			}
			take(1+h[n-1]+1-n, h)
		}
		for i := 0; n >= 4 && i < len(tok); i++ {
			for _, l := range []int{n, n + 1, n - 1} {
				if i+l <= len(tok) && oneSlip(word, tok[i:i+l]) {
					take(2, span(start+i, l))
				}
			}
		}
		start = end
	}
	return cost, hits, ok
}

func span(start, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = start + i
	}
	return out
}

// oneSlip reports whether a becomes b by one letter added, dropped or
// changed, or two neighbours swapped.
func oneSlip(a, b []rune) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	switch len(b) - len(a) {
	case 1:
		return slices.Equal(a[i:], b[i+1:])
	case 0:
		if i == len(a) {
			return false
		}
		if slices.Equal(a[i+1:], b[i+1:]) {
			return true
		}
		return i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && slices.Equal(a[i+2:], b[i+2:])
	}
	return false
}
