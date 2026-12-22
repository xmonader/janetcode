package shell

import "strings"

// lexKind says how the shell reads one byte of a command line.
type lexKind byte

const (
	// lexPlain is unquoted text: words, blanks and operators.
	lexPlain lexKind = iota
	// lexMark is a quote mark or an escaping backslash. The shell removes
	// it and keeps what it quotes.
	lexMark
	// lexQuoted is text taken literally: inside quotes, or escaped.
	lexQuoted
	// lexAnsi is the inside of a $'...' string, escapes not yet decoded.
	lexAnsi
	// lexInner is syntax nested inside a word: a ${...}, or a
	// substitution standing in a double-quoted string. It belongs to the
	// word whole; what a substitution runs is judged on its own.
	lexInner
	// lexComment is a comment, from its # up to the newline.
	lexComment
	// lexJoin is a backslash-newline, which the shell drops.
	lexJoin
)

// maxLexDepth bounds nested substitutions and strings. A line nested
// deeper is reported as not understood.
const maxLexDepth = 48

// lexed is one reading of a command line. Every function that splits a
// line (Segments, Words, stripQuoted, the substitution scan) works from
// it, so that they cannot disagree about where a quote ends. They used to
// track quotes one by one, and none of them knew comments: the apostrophe
// in `ls # don't` opened a string that swallowed every line after it.
type lexed struct {
	kind []lexKind
	// spans are the outermost substitutions, in order.
	spans []substSpan
	// ok is false when the text is not a complete command line as read
	// here: a quote or a substitution is never closed, or a parenthesis
	// has no partner. Nothing may be taken for harmless on such a reading.
	ok bool
}

// lexLine reads a whole command line.
func lexLine(s string) lexed { return lex(s, true) }

// lexPiece reads part of a line that Segments cut out. The comments are
// gone by then, and a # at the start of a word may be the tail of one
// that was cut (`$(x)#y`), so it is text.
func lexPiece(s string) lexed { return lex(s, false) }

func lex(s string, comments bool) lexed {
	l := lexer{s: s, end: len(s), comments: comments}
	l.kind = make([]lexKind, len(s))
	l.ok = true
	l.command(0, 0)
	return l.lexed
}

type lexer struct {
	lexed
	s        string
	end      int // where the text being read stops
	comments bool
	depth    int
	inner    bool // inside a substitution already recorded
}

// Understood reports whether a command line could be read to its end. One
// that could not may run something no splitter saw, so it is neither a
// safe read nor covered by an allow rule's wildcard.
func Understood(command string) bool { return lexLine(command).ok }

func (l *lexer) mark(from, to int, k lexKind) {
	for ; from < to; from++ {
		l.kind[from] = k
	}
}

// joined reports a backslash-newline at i.
func (l *lexer) joined(i int) bool {
	return i+1 < l.end && l.s[i] == '\\' && l.s[i+1] == '\n'
}

// at is the index of the character the shell sees at i, past any
// backslash-newline: `$\<newline>(x)` is `$(x)`. It is l.end at the end.
func (l *lexer) at(i int) int {
	for l.joined(i) {
		i += 2
	}
	return min(i, l.end)
}

func (l *lexer) is(i int, c byte) bool { return i < l.end && l.s[i] == c }

// caseState is where a case statement has been read to. The ) that ends a
// pattern closes nothing, which is why it has to be known.
type caseState int

const (
	caseSubject caseState = iota // the word after case
	caseIn                       // the word in
	casePattern                  // a pattern, up to its )
	caseBody                     // an arm's commands, up to ;;
)

// command reads commands from i up to closer, or to the end when closer
// is 0, and returns the index of the closer (l.end when there is none).
func (l *lexer) command(i int, closer byte) int {
	var (
		word   []byte
		inWord bool
		plain  = true // the word so far is unquoted
		head   = true // the next word names a command
		parens int
		cases  []caseState
	)
	endWord := func() {
		if !inWord {
			return
		}
		w := ""
		if plain {
			w = string(word)
		}
		if n := len(cases); n > 0 && cases[n-1] == caseSubject {
			cases[n-1], head = caseIn, false
		} else if n > 0 && cases[n-1] == caseIn {
			cases[n-1] = casePattern
		} else if w == "esac" && n > 0 && (head || cases[n-1] == casePattern) {
			cases, head = cases[:n-1], false
		} else if w == "case" && head {
			cases, head = append(cases, caseSubject), false
		} else if !leadingKeywords[w] {
			head = false
		}
		word, inWord, plain = word[:0], false, true
	}
	top := func(st caseState) bool { return len(cases) > 0 && cases[len(cases)-1] == st }
	for i < l.end {
		c := l.s[i]
		if l.joined(i) {
			l.mark(i, i+2, lexJoin)
			i += 2
			continue
		}
		if next, ok := l.quoted(i, false); ok {
			i, inWord, plain = next, true, false
			continue
		}
		switch c {
		case '#':
			if l.comments && !inWord {
				from := i
				for i < l.end && l.s[i] != '\n' {
					i++
				}
				l.mark(from, i, lexComment)
				continue
			}
			word, inWord = append(word, c), true
		case ' ', '\t':
			endWord()
		case '\n', ';', '&', '|':
			endWord()
			if c == ';' && top(caseBody) {
				if j := l.at(i + 1); l.is(j, ';') || l.is(j, '&') {
					cases[len(cases)-1] = casePattern
					i = j
				}
			}
			head = true
		case '<', '>':
			endWord()
			if j := l.at(i + 1); l.is(j, '(') {
				i = l.subst(i, j+1, ')')
				inWord, plain = true, false
				continue
			}
		case '(':
			endWord()
			if !top(casePattern) {
				parens++
			}
			head = true
		case ')':
			endWord()
			switch {
			case top(casePattern):
				cases[len(cases)-1] = caseBody
			case parens > 0:
				parens--
			case closer == ')':
				return i
			default:
				l.ok = false
			}
			head = true
		default:
			word, inWord = append(word, c), true
		}
		i++
	}
	endWord()
	if closer != 0 || parens > 0 || len(cases) > 0 {
		l.ok = false
	}
	return l.end
}

// quoted reads what can stand both in plain text and, with dq set, in a
// double-quoted string: an escape, a string, an expansion. ok is false
// when i is at none of them.
func (l *lexer) quoted(i int, dq bool) (next int, ok bool) {
	switch l.s[i] {
	case '\\':
		if i+1 >= l.end {
			return 0, false
		}
		if dq && strings.IndexByte("$`\"\\", l.s[i+1]) < 0 {
			return 0, false
		}
		l.kind[i], l.kind[i+1] = lexMark, lexQuoted
		return i + 2, true
	case '\'':
		if dq {
			return 0, false
		}
		l.kind[i] = lexMark
		return l.single(i + 1), true
	case '"':
		if dq {
			return 0, false
		}
		l.kind[i] = lexMark
		return l.double(i + 1), true
	case '`':
		return l.backtick(i), true
	case '$':
		j := l.at(i + 1)
		if j >= l.end {
			return 0, false
		}
		switch l.s[j] {
		case '(':
			if k := l.at(j + 1); l.is(k, '(') {
				return l.arithmetic(i, k+1), true
			}
			return l.subst(i, j+1, ')'), true
		case '{':
			return l.param(i, j+1, dq), true
		case '\'', '"':
			if dq {
				return 0, false
			}
			l.mark(i, j+1, lexMark)
			if l.s[j] == '"' {
				return l.double(j + 1), true
			}
			return l.ansi(j + 1), true
		}
	}
	return 0, false
}

// single reads a '...' string from just past its opening quote.
func (l *lexer) single(i int) int {
	k := strings.IndexByte(l.s[i:l.end], '\'')
	if k < 0 {
		l.ok = false
		l.mark(i, l.end, lexQuoted)
		return l.end
	}
	l.mark(i, i+k, lexQuoted)
	l.kind[i+k] = lexMark
	return i + k + 1
}

// ansi reads a $'...' string, which only an unescaped quote closes.
func (l *lexer) ansi(i int) int {
	for ; i < l.end; i++ {
		switch {
		case l.s[i] == '\\' && i+1 < l.end:
			l.kind[i], l.kind[i+1] = lexAnsi, lexAnsi
			i++
		case l.s[i] == '\'':
			l.kind[i] = lexMark
			return i + 1
		default:
			l.kind[i] = lexAnsi
		}
	}
	l.ok = false
	return l.end
}

// double reads a "..." string from just past its opening quote. A
// substitution in it starts unquoted, and the string resumes after it.
func (l *lexer) double(i int) int {
	if l.tooDeep() {
		return l.end
	}
	defer func() { l.depth-- }()
	for i < l.end {
		if l.joined(i) {
			l.mark(i, i+2, lexJoin)
			i += 2
			continue
		}
		if l.s[i] == '"' {
			l.kind[i] = lexMark
			return i + 1
		}
		if next, ok := l.quoted(i, true); ok {
			if l.s[i] != '\\' {
				l.mark(i, next, lexInner)
			}
			i = next
			continue
		}
		l.kind[i] = lexQuoted
		i++
	}
	l.ok = false
	return l.end
}

// tooDeep enters one more level of nesting, or gives the line up. A caller
// that gets false leaves the level itself.
func (l *lexer) tooDeep() bool {
	if l.depth >= maxLexDepth {
		l.ok = false
		return true
	}
	l.depth++
	return false
}

// subst reads a substitution that opens at from and whose commands start
// at body, records it, and returns the index just past its closer.
func (l *lexer) subst(from, body int, closer byte) int {
	if l.tooDeep() {
		return l.end
	}
	defer func() { l.depth-- }()
	outer := l.inner
	l.inner = true
	e := l.command(body, closer)
	l.inner = outer
	past := min(e+1, l.end)
	l.record(from, past, l.s[body:e])
	return past
}

func (l *lexer) record(from, to int, body string) {
	if !l.inner {
		l.spans = append(l.spans, substSpan{from: from, to: to, body: body})
	}
}

// backtick reads a `...` substitution. Its text runs to the next backtick
// that is not escaped, whatever quotes stand between.
func (l *lexer) backtick(i int) int {
	if l.tooDeep() {
		return l.end
	}
	defer func() { l.depth-- }()
	e := i + 1
	for e < l.end && l.s[e] != '`' {
		if l.s[e] == '\\' {
			e++
		}
		e++
	}
	if e >= l.end {
		e, l.ok = l.end, false
	}
	outer, end := l.inner, l.end
	l.inner, l.end = true, e
	l.command(i+1, 0)
	l.inner, l.end = outer, end
	past := min(e+1, l.end)
	l.record(i, past, l.s[i+1:e])
	return past
}

// arithmetic reads a $((...)) expansion that opens at from, from just past
// its second parenthesis. Its text can still hold substitutions.
func (l *lexer) arithmetic(from, i int) int {
	return l.expansion(from, i, func(i, parens int) (int, bool) {
		if parens > 0 || l.s[i] != ')' {
			return 0, false
		}
		if j := l.at(i + 1); l.is(j, ')') {
			return j + 1, true
		}
		return 0, false
	}, false)
}

// param reads a ${...} expansion that opens at from, from just past its
// brace. A # in it is an operator, and it can hold strings with a } in
// them. Inside a double-quoted string a single quote in it is only text,
// except after the operators that take a pattern.
func (l *lexer) param(from, i int, dq bool) int {
	text := dq
	if j := i; dq {
		for j < l.end && (l.s[j] == '!' || l.s[j] == '_' || isAlnum(l.s[j])) {
			j++
		}
		text = j >= l.end || strings.IndexByte("#%/^,", l.s[j]) < 0
	}
	return l.expansion(from, i, func(i, _ int) (int, bool) { return i + 1, l.s[i] == '}' }, text)
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// expansion reads the inside of ${...} or $((...)) up to where closes says
// it ends. All of it is one piece of the word that holds it.
func (l *lexer) expansion(from, i int, closes func(i, parens int) (int, bool), quoteIsText bool) int {
	if l.tooDeep() {
		return l.end
	}
	defer func() { l.depth-- }()
	parens := 0
	for i < l.end {
		if past, ok := closes(i, parens); ok {
			l.mark(from, past, lexInner)
			return past
		}
		if !(quoteIsText && l.s[i] == '\'') {
			if next, ok := l.quoted(i, false); ok {
				i = next
				continue
			}
		}
		switch l.s[i] {
		case '(':
			parens++
		case ')':
			parens--
		}
		i++
	}
	l.ok = false
	l.mark(from, l.end, lexInner)
	return l.end
}
