package tool

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/xmonader/janetcode/internal/repomap"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// A whole-file read_file of a long source file can be answered with an
// outline of it (config outline_reads): the head of the file and each
// definition with its line, so the model reads only the part it needs.
// Asking the same way again returns the text. The caller turns it on per
// call with WithOutline, so only the model's own reads are outlined, not
// a script's or the harness's.

// OutlineMarker starts every outline; the eval harness counts results
// carrying it, and the agent tells an outline from a read by it.
const OutlineMarker = "[outline only: "

const (
	outlineMinLines = 400
	outlineMinBytes = 12000 // about 3000 tokens
	outlineMinDefs  = 5
	outlineHead     = 30  // leading lines shown as they are
	outlineMaxLine  = 160 // of a definition's source line
	outlineMaxShare = 3   // an outline is under 1/3 of the file
)

type outlineKey struct{}

// WithOutline lets a read_file run under ctx answer with an outline.
func WithOutline(ctx context.Context) context.Context {
	return context.WithValue(ctx, outlineKey{}, true)
}

func outlineAllowed(ctx context.Context) bool {
	on, _ := ctx.Value(outlineKey{}).(bool)
	return on
}

// outline is the answer for the file, or "" when it should be read as it
// is: short, not source, too few definitions, or an outline that would
// not save much. text is the decoded content lines was split from.
func outline(path string, text []byte, lines []string, sym repomap.Parser) string {
	if len(lines) < outlineMinLines || len(text) < outlineMinBytes {
		return ""
	}
	defs := repomap.AllDefs(path, text, sym)
	if len(defs) < outlineMinDefs {
		return ""
	}
	all := "everything"
	if len(lines) > 2000 {
		all = "the first 2000 lines"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%slong file, %d lines. Read the part you need with read_file offset/limit, or call read_file again with limit: 2000 to get %s.]\n", OutlineMarker, len(lines), all)
	for i, l := range lines[:outlineHead] {
		fmt.Fprintf(&b, "%d\t%s\n", i+1, textfmt.Clip(l, outlineMaxLine))
	}
	b.WriteString("\nDefinitions (line: source):\n")
	for _, d := range defs {
		if d.Line < 1 || d.Line > len(lines) {
			continue
		}
		l := lines[d.Line-1]
		indent := ""
		if strings.TrimLeftFunc(l, unicode.IsSpace) != l {
			indent = "  "
		}
		fmt.Fprintf(&b, "%d: %s%s\n", d.Line, indent, textfmt.Clip(strings.TrimSpace(l), outlineMaxLine))
	}
	if b.Len() >= len(text)/outlineMaxShare {
		return ""
	}
	return textfmt.Truncate(b.String())
}

// OutlinedLines is the file length an outline result states, and whether
// the result is an outline at all.
func OutlinedLines(result string) (int, bool) {
	rest, ok := strings.CutPrefix(result, OutlineMarker+"long file, ")
	if !ok {
		return 0, false
	}
	var n int
	_, err := fmt.Sscanf(rest, "%d lines", &n)
	return n, err == nil
}
