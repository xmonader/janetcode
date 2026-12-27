package shell

import "strings"

// StripHeredocs returns s with each here-document taken out: the <<word
// operator becomes a blank and the body, with its terminator line, is
// removed. A body is text fed to a command's stdin, not command lines,
// but a splitter that knows nothing of here-documents cuts it at its
// newlines and judges every line as a command: the commit message in
// `git commit -F - <<'EOF'` or in `git commit -m "$(cat <<'EOF' ...)"`
// came out as commands no rule names. The command the here-document
// feeds stays, and is judged as it would be with its stdin from a file.
//
// The line is read by the lexer everything else uses. It had a reader of
// its own, which took the << in `(ls)# <<A` for an operator and dropped the
// commands after it unseen.
//
// It is conservative: when anything on the line is outside what it reads
// with certainty it returns s unchanged, and the line is judged line by
// line. That is the case for arithmetic, whose << is a shift; parameter
// expansions and backticks; quotes or parentheses that do not balance; a
// delimiter that is empty, or holds a $ or a newline; a body that never
// meets its terminator, or could meet it on another line in another shell;
// and an unquoted delimiter whose body holds a substitution, which the
// shell would run.
func StripHeredocs(s string) string {
	out, _, ok := cutHeredocs(s, " ")
	if !ok {
		return s
	}
	return out
}

// cutHeredocs is StripHeredocs with each operator replaced by mark, and the
// documents themselves returned. ok is false when s holds no
// here-document or cannot be read with certainty.
func cutHeredocs(s, mark string) (out string, docs []heredocText, ok bool) {
	if !strings.Contains(s, "<<") {
		return s, nil, false
	}
	l := lexer{s: s, end: len(s), comments: true, docs: &heredocs{}}
	l.kind = make([]lexKind, len(s))
	l.ok = true
	l.command(0, 0)
	if l.docs.unsure || !l.ok || len(l.docs.cuts) == 0 {
		return s, nil, false
	}
	var b strings.Builder
	last := 0
	for _, c := range l.docs.cuts {
		b.WriteString(s[last:c.from])
		if c.with != "" {
			b.WriteString(mark)
		}
		last = c.to
	}
	b.WriteString(s[last:])
	return b.String(), l.docs.docs, true
}

// heredocs is what the lexer notes about here-documents while it reads.
type heredocs struct {
	open   []heredoc // operators whose body is still to come
	cuts   []cut
	unsure bool
	docs   []heredocText
}

// heredocText is one here-document as the command reading it receives it.
type heredocText struct {
	body   string
	quoted bool // nothing in it is expanded by the shell
}

type heredoc struct {
	delim        string
	quoted, tabs bool
}

// cut replaces s[from:to].
type cut struct {
	from, to int
	with     string
}

// unsure gives up on taking here-documents out of the line.
func (l *lexer) unsure() {
	if l.docs != nil {
		l.docs.unsure = true
	}
}

// enter and leave stand around one list of commands. A body belongs to the
// list its operator is in: shells differ on `$(cat <<A)` with the body
// after it, and on a newline in a substitution that follows the operator.
func (d *heredocs) enter() []heredoc {
	outer := d.open
	d.open = nil
	return outer
}

func (d *heredocs) leave(outer []heredoc) {
	d.unsure = d.unsure || len(d.open) > 0
	d.open = outer
}

// operator reads the << at i with its delimiter and returns where they
// end. ok is false when there is no here-document operator at i.
func (d *heredocs) operator(l *lexer, i int) (next int, ok bool) {
	if !l.is(l.at(i+1), '<') {
		return 0, false
	}
	if l.joined(i + 1) {
		d.unsure = true
		return 0, false
	}
	if l.is(i+2, '<') {
		return i + 3, true // <<<: a string, not a document
	}
	j := i + 2
	h := heredoc{tabs: l.is(j, '-')}
	if h.tabs {
		j++
	}
	for l.is(j, ' ') || l.is(j, '\t') {
		j++
	}
	k := j
	for k < l.end && strings.IndexByte(" \t\n;&|<>()", l.s[k]) < 0 {
		if past, quoted := l.quoted(k, false); quoted {
			k = past
		} else {
			k++
		}
	}
	word := l.s[j:k]
	if words := Words(word); len(words) == 1 {
		h.delim = words[0]
	}
	h.quoted = strings.ContainsAny(word, `'"\`)
	if h.delim == "" || strings.ContainsAny(word, "$`\n") {
		d.unsure = true
	}
	d.open = append(d.open, h)
	d.cuts = append(d.cuts, cut{i, k, " "})
	return k, true
}

// bodies passes over the bodies of the open here-documents, which start at
// i, and returns where the line goes on.
func (d *heredocs) bodies(l *lexer, i int) int {
	from := i
	for _, h := range d.open {
		end, ok := h.body(l.s[i:l.end])
		if !ok {
			d.unsure = true
			break
		}
		d.docs = append(d.docs, heredocText{h.text(l.s[i : i+end]), h.quoted})
		i += end
	}
	d.open = nil
	if i > from {
		d.cuts = append(d.cuts, cut{from, i, ""})
	}
	return i
}

// body is the length of the here-document text begins with, its terminator
// line included. ok is false when it does not end, or ends on a line that
// is not certain, or when the shell would run something in it.
func (h heredoc) body(text string) (n int, ok bool) {
	joined, parts := "", 0
	var all strings.Builder
	for n < len(text) {
		line, _, more := strings.Cut(text[n:], "\n")
		n += len(line)
		if more {
			n++
		}
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if !h.quoted {
			// The shell joins a line that ends in a backslash to the next.
			parts++
			if bs := len(line) - len(strings.TrimRight(line, `\`)); bs%2 == 1 && more {
				joined += line[:len(line)-1]
				continue
			}
			line = joined + line
			joined = ""
		}
		if line == h.delim {
			return n, parts <= 1 && (h.quoted || !substitutes(all.String()))
		}
		parts = 0
		all.WriteString(line)
		all.WriteByte('\n')
	}
	return 0, false
}

// text is a document without its terminator line, given the document with it.
func (h heredoc) text(doc string) string {
	lines := strings.Split(strings.TrimSuffix(doc, "\n"), "\n")
	lines = lines[:len(lines)-1]
	if h.tabs {
		for i := range lines {
			lines[i] = strings.TrimLeft(lines[i], "\t")
		}
	}
	return strings.Join(lines, "\n")
}

// substitutes reports text of an unquoted here-document that runs a command.
func substitutes(body string) bool {
	return strings.Contains(body, "$(") || strings.Contains(body, "`") ||
		strings.Contains(body, "${ ") || strings.Contains(body, "${|") || strings.Contains(body, "${\t") || strings.Contains(body, "${\n")
}
