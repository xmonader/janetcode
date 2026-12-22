package shell

import (
	"regexp"
	"strings"
)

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
	// defs are where a function definition's name ends: at the ( of its ().
	defs []int
	// ok is false when the text is not a complete command line as read
	// here: a quote or a substitution is never closed, or a parenthesis
	// has no partner. It is false as well when the shell would evaluate
	// text this reading cannot see: bash runs the $(...) it finds in an
	// array subscript, also one that only came out of another command, as
	// in $(( $(cat f) )). And it is false when the line defines a function,
	// whose name no longer means what a safe list or an allow rule takes it
	// for. Nothing may be taken for harmless then.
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
	l.ok = l.ok && !l.defines
	return l.lexed
}

type lexer struct {
	lexed
	s        string
	end      int // where the text being read stops
	comments bool
	depth    int
	defines  bool      // a function is defined, see lexed.ok
	inner    bool      // inside a substitution already recorded
	unknown  int       // substitutions read whose output could be anything
	work     int       // bytes scanned to tell $((...)) from $( (...) )
	dq       bool      // inside a ${...} of a double-quoted string
	docs     *heredocs // when here-documents are read, see StripHeredocs
}

// printsPlainly reports a command whose output is known to be a number, a
// revision or an absolute path: it cannot be an option of the command it
// is handed to, nor a subscript that runs something. The name of a branch
// or a tag is none of these: a clone can bring one called --output=f.
func printsPlainly(command string) bool {
	return len(command) <= 256 && plainOutput.MatchString(command)
}

var plainOutput = regexp.MustCompile(`^\s*(?:` +
	`pwd|date \+%s|wc -[clmw]+ *< *[\w./-]+` +
	`|(?:which|command -v) [\w.+-]+` +
	`|stat -c ?'?%[sYXZWi]'? [\w./][\w./-]*` +
	`|git log -1 --format=%[hH](?: [A-Za-z@][\w@~^./-]*)?` +
	`|git merge-base(?: [A-Za-z@][\w@~^./-]*){2}` +
	`|git rev-list (?:-n ?1|-1|--max-count=1|--count)(?: [A-Za-z@][\w@~^./-]*)` +
	`|git rev-parse(?: --(?:short|verify|show-toplevel))*(?: [A-Za-z@][\w@~^./-]*)?` +
	`|[^|;&\n]+(?:\|[^|;&\n]+)*\| *wc -[clmw]+` +
	`)\s*$`)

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

// blanks is the index of the first byte from i on that is no blank.
func (l *lexer) blanks(i int) int {
	for i = l.at(i); l.is(i, ' ') || l.is(i, '\t'); {
		i = l.at(i + 1)
	}
	return i
}

// opensCommand are the words a command, or a name and then a command, can
// follow, beside the leadingKeywords.
var opensCommand = map[string]bool{"time": true, "coproc": true, "function": true, "for": true, "select": true}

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
		groups int // open { ... }
		cases  []caseState
		naming string // time, coproc, function or for, just read
		named  bool   // the last word was a command's name
	)
	if l.docs != nil {
		defer l.docs.leave(l.docs.enter())
	}
	endWord := func() {
		if !inWord {
			return
		}
		w := ""
		if plain {
			w = string(word)
		}
		after := naming
		naming, named = "", false
		if n := len(cases); n > 0 && cases[n-1] == caseSubject {
			cases[n-1], head = caseIn, false
		} else if n > 0 && cases[n-1] == caseIn {
			cases[n-1] = casePattern
		} else if w == "esac" && n > 0 && (head || cases[n-1] == casePattern) {
			cases, head = cases[:n-1], true // a keyword may follow
		} else if w == "case" && head {
			cases, head = append(cases, caseSubject), false
		} else if w == "{" && head {
			groups++
		} else if w == "}" && head {
			groups--
		} else if w == "]]" {
			head = true
		} else if head && opensCommand[w] {
			naming = w
			l.defines = l.defines || w == "function"
		} else if head && after == "time" && (w == "-p" || w == "--") {
			naming = after
		} else if head && (after == "coproc" || after == "function" || after == "for" || after == "select") {
			named = after == "function" // its name: the command is still to come
		} else if !leadingKeywords[w] {
			named, head = head, false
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
			if l.docs != nil && len(l.docs.open) > 0 && strings.Contains(l.s[i:next], "\n") {
				l.docs.unsure = true // which newline the body follows is not certain
			}
			i, inWord, plain = next, true, false
			continue
		}
		if c == '}' && closer == '}' && !inWord && head && groups == 0 {
			return i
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
			head, naming, named = true, "", false
			if c == '\n' && l.docs != nil {
				i = l.docs.bodies(l, i+1)
				continue
			}
		case '<', '>':
			endWord()
			if c == '<' && l.docs != nil {
				if next, ok := l.docs.operator(l, i); ok {
					i = next
					continue
				}
			}
			if j := l.at(i + 1); l.is(j, '(') {
				i = l.subst(i, j+1, ')')
				inWord, plain = true, false
				continue
			}
		case '(':
			array := len(word) > 0 && word[len(word)-1] == '='
			endWord()
			if array || l.is(l.at(i+1), '(') {
				l.unsure() // no command, and in ((...)) a << is a shift
			}
			if named && !array && !top(casePattern) && l.is(l.blanks(i+1), ')') {
				l.defs, l.defines = append(l.defs, i), true
			}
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
		return l.backtick(i, dq), true
	case '$':
		j := l.at(i + 1)
		if j >= l.end {
			return 0, false
		}
		switch l.s[j] {
		case '(':
			if k := l.at(j + 1); l.is(k, '(') {
				if e := l.arithmeticEnd(k + 1); e > 0 {
					return l.arithmetic(i, k+1, e), true
				}
				// $((a); b) is a substitution that starts with a subshell.
			}
			return l.subst(i, j+1, ')'), true
		case '[':
			// The old spelling of $((...)).
			l.ok = false
			l.unsure()
			return l.expansion(i, j+1, func(i int) (int, bool) { return i + 1, l.s[i] == ']' }, false), true
		case '{':
			// ${ cmd; } and ${| cmd; } run cmd (bash 5.3).
			if k := l.at(j + 1); k < l.end && strings.IndexByte(" \t\n|", l.s[k]) >= 0 {
				if l.s[k] == '|' {
					k++
				}
				return l.subst(i, k, '}'), true
			}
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
	outer, str := l.inner, l.dq
	l.inner, l.dq = true, false
	e := l.command(body, closer)
	l.inner, l.dq = outer, str
	past := min(e+1, l.end)
	l.record(from, past, l.s[body:e])
	return past
}

func (l *lexer) record(from, to int, body string) {
	if !printsPlainly(body) {
		l.unknown++
	}
	if !l.inner {
		l.spans = append(l.spans, substSpan{from: from, to: to, body: body})
	}
}

// backtick reads a `...` substitution. Its text runs to the next backtick
// that is not escaped, whatever quotes stand between, and the escapes are
// taken off before it runs: a nested substitution is written \`...\`.
func (l *lexer) backtick(i int, dq bool) int {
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
	l.unsure()
	outer, end, str := l.inner, l.end, l.dq
	l.inner, l.end, l.dq = true, e, false
	l.command(i+1, 0)
	l.inner, l.end, l.dq = outer, end, str
	past := min(e+1, l.end)
	escaped := "$`\\"
	if dq {
		escaped += `"`
	}
	var body strings.Builder
	for j := i + 1; j < e; j++ {
		if l.s[j] == '\\' && j+1 < e && strings.IndexByte(escaped, l.s[j+1]) >= 0 {
			j++
		}
		body.WriteByte(l.s[j])
	}
	l.record(i, past, body.String())
	return past
}

// maxArithmeticScan bounds what a line can cost in arithmeticEnd, which
// looks ahead from every $(( in it.
const maxArithmeticScan = 1 << 20

// arithmeticEnd is the index of the )) that closes a $(( whose text
// starts at i, or 0 when the parentheses do not close together: then it is
// no arithmetic but a substitution holding a subshell, `$((rm x); ls)`.
func (l *lexer) arithmeticEnd(i int) int {
	parens, quote := 0, byte(0)
	for ; i < l.end; i++ {
		if l.work++; l.work > maxArithmeticScan {
			l.ok = false
			return 0
		}
		c := l.s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			parens++
		case c == ')' && parens > 0:
			parens--
		case c == ')':
			if l.is(l.at(i+1), ')') {
				return i
			}
			return 0
		}
	}
	return 0
}

// arithmetic reads a $((...)) expansion that opens at from, whose text is
// what stands between i and the )) at e. A substitution in it cannot reach
// past that.
func (l *lexer) arithmetic(from, i, e int) int {
	l.unsure()
	unknown, end, str := l.unknown, l.end, l.dq
	l.end, l.dq = e, true
	l.expansion(from, i, nil, false)
	l.end, l.dq = end, str
	l.evaluated(i, e, unknown)
	past := l.at(e+1) + 1
	l.mark(from, past, lexInner)
	return past
}

// evaluated is called for text that bash evaluates as arithmetic. A
// variable in it is one the user's environment holds, but what a command
// printed, or a quote kept back, can be a subscript that runs something.
func (l *lexer) evaluated(from, to, unknown int) {
	if l.unknown != unknown || strings.ContainsAny(l.s[from:to], "\\'") {
		l.ok = false
	}
}

// param reads a ${...} expansion that opens at from, from just past its
// brace. A # in it is an operator, and it can hold strings with a } in
// them. Inside a double-quoted string a single quote in it quotes nothing,
// except after the operators that take a pattern (see softQuote).
func (l *lexer) param(from, i int, dq bool) int {
	l.unsure()
	defer func(was bool) { l.dq = was }(l.dq)
	l.dq = l.dq || dq
	j := i
	if j < l.end && strings.IndexByte("@*?-$#", l.s[j]) >= 0 {
		j++
	}
	for j < l.end && (l.s[j] == '!' || l.s[j] == '_' || isAlnum(l.s[j])) {
		j++
	}
	op, arg := byte(0), byte(0)
	if j < l.end {
		op = l.s[j]
	}
	if op == ':' && j+1 < l.end {
		arg = l.s[j+1]
	}
	unknown := l.unknown
	next := l.expansion(from, i, func(i int) (int, bool) { return i + 1, l.s[i] == '}' },
		l.dq && strings.IndexByte("#%/^,", op) < 0)
	switch {
	case op == '=', arg == '=':
		l.ok = false // it sets the variable, which a later word may evaluate
	case op == '[', op == ':' && strings.IndexByte("-+?", arg) < 0:
		l.evaluated(i, next, unknown) // a subscript, or an offset
	}
	return next
}

// softQuote reads a '...' in the text of a "${x:-...}" from just past its
// opening quote. Bash looks for the closing quote when it reads the line,
// so a } between the two closes nothing, and then expands what stands
// between them all the same: "${x:-'$(cmd)'}" runs cmd. Other shells take
// the quote for text from the start, so a line where that would make a
// difference is not understood.
func (l *lexer) softQuote(i int) int {
	k := strings.IndexByte(l.s[i:l.end], '\'')
	if k < 0 {
		l.ok = false
		return l.end
	}
	if strings.ContainsAny(l.s[i:i+k], "}\"\\") {
		l.ok = false
	}
	end := l.end
	l.end = i + k
	l.expansion(i, i, nil, false)
	l.end = end
	return i + k + 1
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// expansion reads the inside of ${...} or $((...)) up to where closes says
// it ends, or with no closes to the end of the text. All of it is one piece of the word that holds it.
func (l *lexer) expansion(from, i int, closes func(i int) (int, bool), quoteIsText bool) int {
	if l.tooDeep() {
		return l.end
	}
	defer func() { l.depth-- }()
	for i < l.end {
		if closes != nil {
			if past, ok := closes(i); ok {
				l.mark(from, past, lexInner)
				return past
			}
		}
		if c := l.s[i]; closes != nil && (c == '<' || c == '>') {
			// The text of ${x:-<(cmd)} is expanded like any word's.
			if j := l.at(i + 1); l.is(j, '(') {
				i = l.subst(i, j+1, ')')
				continue
			}
		}
		if quoteIsText && l.s[i] == '\'' {
			i = l.softQuote(i + 1)
			continue
		}
		if next, ok := l.quoted(i, false); ok {
			i = next
			continue
		}
		i++
	}
	if closes != nil {
		l.ok = false
	}
	l.mark(from, l.end, lexInner)
	return l.end
}
