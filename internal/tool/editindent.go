package tool

import (
	"fmt"
	"strings"
)

// The last rung of edit_file's ladder. A weak model often quotes the right
// lines with the wrong indentation: tabs where the file has spaces, one
// level too shallow, or the whole block dedented. Refusing costs a round
// trip to be told something that was never ambiguous, but guessing is only
// safe when the lines themselves are unambiguous, so this rung matches
// whole lines with their leading whitespace removed (and inner runs of
// whitespace collapsed), requires one match, and then moves new_string by
// the same indentation the quoted lines were off by. The result is
// reported as adjusted, so the model checks it. JANETCODE_OFF=reindent
// removes the rung.

const noteReindent = "indentation adjusted: old_string matched the file's lines only after ignoring leading whitespace, and new_string was re-indented to the file's indentation; check the result"

// indentKey reduces a line to what this rung compares.
func indentKey(line string) string {
	return fold(strings.Join(strings.Fields(line), " ")).text
}

func leadingWS(s string) string {
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}

// indentMatch is one window of the file that old matches ignoring indent.
type indentMatch struct {
	span  [2]int
	first int      // index of the first line of the window
	lines []string // the window's lines in the file
}

// matchIndent finds whole-line windows equal to old's lines ignoring
// leading whitespace. Like matchLines it only applies to whole lines.
func matchIndent(content, old string) []indentMatch {
	if strings.TrimSpace(old) == "" {
		return nil
	}
	trailing := strings.HasSuffix(old, "\n")
	oldLines := strings.Split(strings.TrimSuffix(old, "\n"), "\n")
	cs := splitLineSpans(content)
	want := make([]string, len(oldLines))
	for i, l := range oldLines {
		want[i] = indentKey(l)
	}
	var out []indentMatch
	for i := 0; i+len(want) <= len(cs.lines); {
		ok := true
		for j := range want {
			if indentKey(cs.lines[i+j]) != want[j] {
				ok = false
				break
			}
		}
		if !ok {
			i++
			continue
		}
		end := cs.starts[i+len(want)]
		if !trailing {
			end = cs.starts[i+len(want)-1] + len(cs.lines[i+len(want)-1])
		}
		out = append(out, indentMatch{span: [2]int{cs.starts[i], end}, first: i, lines: cs.lines[i : i+len(want)]})
		i += len(want) // windows never overlap
	}
	return out
}

// spaceUnit guesses the width of one indent level from a set of lines: the
// smallest positive difference between distinct space indents.
func spaceUnit(lines []string) int {
	seen := map[int]bool{}
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		w := leadingWS(l)
		if !strings.Contains(w, "\t") {
			seen[len(w)] = true
		}
	}
	best := 0
	for a := range seen {
		for b := range seen {
			if d := a - b; d > 0 && (best == 0 || d < best) {
				best = d
			}
		}
	}
	return best
}

// levelsOf counts the indent levels in ws and the spaces left over.
func levelsOf(ws string, unit int) (int, int) {
	t := strings.Count(ws, "\t")
	s := strings.Count(ws, " ")
	if unit <= 0 {
		return t, s
	}
	return t + s/unit, s % unit
}

// reindent rewrites new so that old's indentation maps onto the file's.
func reindent(old, new string, fileLines []string) string {
	oldLines := strings.Split(strings.TrimSuffix(old, "\n"), "\n")
	newLines := strings.Split(new, "\n")
	var oldBase, fileBase string
	for i, l := range oldLines {
		if strings.TrimSpace(l) != "" && i < len(fileLines) {
			oldBase, fileBase = leadingWS(l), leadingWS(fileLines[i])
			break
		}
	}
	if oldBase == fileBase {
		return new
	}
	uo := spaceUnit(append(append([]string{}, oldLines...), newLines...))
	uf := spaceUnit(fileLines)
	fileTabs := strings.Contains(fileBase, "\t")
	for _, l := range fileLines {
		if strings.Contains(leadingWS(l), "\t") {
			fileTabs = true
		}
	}
	if uo == 0 {
		uo = 4
		if strings.Count(oldBase, " ") > 0 && !strings.Contains(oldBase, "\t") {
			uo = len(oldBase)
		}
	}
	if uf == 0 {
		uf = uo
	}
	fileUnit := strings.Repeat(" ", uf)
	if fileTabs {
		fileUnit = "\t"
	}
	// convert expresses extra (indent beyond the base) in the file's style.
	convert := func(extra string) string {
		n, rem := levelsOf(extra, uo)
		return strings.Repeat(fileUnit, n) + strings.Repeat(" ", rem)
	}
	out := make([]string, len(newLines))
	for i, l := range newLines {
		if strings.TrimSpace(l) == "" {
			out[i] = l
			continue
		}
		w := leadingWS(l)
		body := l[len(w):]
		switch {
		case strings.HasPrefix(w, oldBase):
			out[i] = fileBase + convert(w[len(oldBase):]) + body
		case strings.HasPrefix(oldBase, w):
			// dedented below the quoted base: drop levels from the file's.
			n, _ := levelsOf(oldBase[len(w):], uo)
			nb := fileBase
			for ; n > 0 && strings.HasSuffix(nb, fileUnit); n-- {
				nb = strings.TrimSuffix(nb, fileUnit)
			}
			out[i] = nb + body
		default:
			out[i] = fileBase + body
		}
	}
	return strings.Join(out, "\n")
}

// applyReindent is the rung itself: ok is false when nothing matched.
func (e oneEdit) applyReindent(content, display, where string) (string, int, string, bool, error) {
	ms := matchIndent(content, e.Old)
	if len(ms) == 0 {
		return "", 0, "", false, nil
	}
	if len(ms) > 1 && !e.ReplaceAll {
		var ls []string
		for _, m := range ms {
			ls = append(ls, fmt.Sprint(m.first+1))
		}
		return "", 0, "", true, fmt.Errorf("%sold_string matches %d places in %s once indentation is ignored (starting at lines %s); quote more context or set replace_all", where, len(ms), display, strings.Join(ls, ", "))
	}
	if !e.ReplaceAll {
		ms = ms[:1]
	}
	var b strings.Builder
	prev := 0
	for _, m := range ms {
		b.WriteString(content[prev:m.span[0]])
		b.WriteString(reindent(e.Old, e.New, m.lines))
		prev = m.span[1]
	}
	b.WriteString(content[prev:])
	return b.String(), len(ms), where + noteReindent, true, nil
}
