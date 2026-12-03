package tui

import "strings"

// codeBlocks returns the fenced code blocks of a markdown text, in reading
// order, each as the lines between its fences. It reads the raw markdown
// rather than the rendered transcript, so a copied block carries no
// styling and no wrapping the terminal width put in.
//
// A fence is three or more backticks or tildes. A block closes only on a
// fence of the same character at least as long as the one that opened it,
// with nothing after it, so a ```` block that shows a ``` example, or a
// ~~~ block holding backticks, comes out whole. The opening fence may be
// indented, as models indent code inside a list item; that indent is taken
// off the block's lines so the copy pastes at the margin. A block the
// reply never closed (a reply cut off mid-block) runs to the end, the way
// markdown renders it.
func codeBlocks(md string) []string {
	var out []string
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		indent, ch, n, ok := openingFence(lines[i])
		if !ok {
			continue
		}
		var body []string
		j := i + 1
		for ; j < len(lines); j++ {
			if closesFence(lines[j], indent, ch, n) {
				break
			}
			body = append(body, dedent(lines[j], indent))
		}
		if j == len(lines) && len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
			// Unclosed: the reply's own final newline is not a line of
			// the block.
			body = body[:len(body)-1]
		}
		out = append(out, strings.Join(body, "\n"))
		i = j
	}
	return out
}

// openingFence reports whether line opens a fenced block: its indent, the
// fence character and the fence's length. A backtick fence's info string
// may not hold a backtick, which is what keeps inline code like
// ```x``` on one line from opening a block.
func openingFence(line string) (indent int, ch byte, n int, ok bool) {
	t := strings.TrimLeft(line, " \t")
	indent = len(line) - len(t)
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return 0, 0, 0, false
	}
	ch = t[0]
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 || (ch == '`' && strings.Contains(t[n:], "`")) {
		return 0, 0, 0, false
	}
	return indent, ch, n, true
}

// closesFence reports whether line closes a block opened by n of ch at
// indent. A fence indented more than three spaces past the opener is the
// block's content (a docstring showing a markdown example), as markdown
// reads it, not its end.
func closesFence(line string, indent int, ch byte, n int) bool {
	t := strings.TrimSpace(line)
	if len(line)-len(strings.TrimLeft(line, " \t")) > indent+3 || len(t) < n {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] != ch {
			return false
		}
	}
	return true
}

// dedent takes up to indent leading spaces or tabs off line: the block's
// own indentation inside the fence stays.
func dedent(line string, indent int) string {
	i := 0
	for i < indent && i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[i:]
}
