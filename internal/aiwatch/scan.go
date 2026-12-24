package aiwatch

import (
	"path"
	"regexp"
	"strings"
)

// Which comments ask for something is decided by a small lexer per
// language family, not a regexp over lines: a "// AI!" inside a string
// literal is data, and prose files have no comments at all, so only the
// extensions listed here are read. It is not a parser: a shell heredoc
// or a regex literal holding a quote can still mislead it.

type syntax struct {
	line  []string
	block [][2]string
	// quotes are the characters that open a string.
	quotes string
	// multi are the quotes whose strings run over lines.
	multi string
	// triple: """ and ''' open strings that run over lines.
	triple bool
	// charQuote: ' opens a character literal, so only when it closes
	// within a few bytes (a Rust lifetime or a Haskell prime does not).
	charQuote bool
	// spaced: a comment marker counts only at the start of a line or
	// after a blank ($#, ${x#y}, a URL fragment in YAML).
	spaced bool
	// wordQuote: a quote opens a string only where a value can start, so
	// the apostrophe in a plain YAML scalar does not.
	wordQuote bool
}

var (
	cLike    = syntax{line: []string{"//"}, block: [][2]string{{"/*", "*/"}}, quotes: `"'`, charQuote: true}
	goLang   = syntax{line: []string{"//"}, block: [][2]string{{"/*", "*/"}}, quotes: "\"'`", multi: "`", charQuote: true}
	jsLang   = syntax{line: []string{"//"}, block: [][2]string{{"/*", "*/"}}, quotes: "\"'`", multi: "`"}
	phpLang  = syntax{line: []string{"//", "#"}, block: [][2]string{{"/*", "*/"}}, quotes: `"'`, multi: `"'`}
	python   = syntax{line: []string{"#"}, quotes: `"'`, triple: true}
	hashLang = syntax{line: []string{"#"}, quotes: `"'`, spaced: true, wordQuote: true}
	shLang   = syntax{line: []string{"#"}, quotes: "\"'`", multi: "\"'`", spaced: true}
	rbLang   = syntax{line: []string{"#"}, quotes: `"'`, spaced: true}
	sqlLang  = syntax{line: []string{"--"}, block: [][2]string{{"/*", "*/"}}, quotes: `"'`, multi: `'`}
	luaLang  = syntax{line: []string{"--"}, block: [][2]string{{"--[[", "]]"}}, quotes: `"'`}
	hsLang   = syntax{line: []string{"--"}, block: [][2]string{{"{-", "-}"}}, quotes: `"'`, charQuote: true}
	lisp     = syntax{line: []string{";"}, quotes: `"`, multi: `"`}
	cssLang  = syntax{block: [][2]string{{"/*", "*/"}}, quotes: `"'`}
	scssLang = syntax{line: []string{"//"}, block: [][2]string{{"/*", "*/"}}, quotes: `"'`}
	xmlLang  = syntax{block: [][2]string{{"<!--", "-->"}}}
	sfcLang  = syntax{line: []string{"//"}, block: [][2]string{{"<!--", "-->"}, {"/*", "*/"}}, quotes: "\"'`", multi: "`", wordQuote: true}
)

var byExt = map[string]*syntax{}

func init() {
	add := func(s syntax, exts string) {
		for _, e := range strings.Fields(exts) {
			byExt[e] = &s
		}
	}
	add(goLang, ".go")
	add(cLike, ".c .h .cc .cpp .cxx .hpp .hh .cs .java .kt .kts .swift .rs .scala .zig .dart .proto .m .mm .groovy .gradle")
	add(jsLang, ".js .jsx .ts .tsx .mjs .cjs .mts .cts")
	add(phpLang, ".php")
	add(python, ".py .pyi")
	add(hashLang, ".yaml .yml .toml .tf .hcl .nix .cmake .mk .r .jl .ex .exs .pl .pm .ps1")
	add(shLang, ".sh .bash .zsh .fish")
	add(rbLang, ".rb .rake")
	add(sqlLang, ".sql")
	add(luaLang, ".lua")
	add(hsLang, ".hs .elm")
	add(lisp, ".lisp .lsp .cl .el .clj .cljs .cljc .scm .rkt")
	add(cssLang, ".css")
	add(scssLang, ".scss .less")
	add(xmlLang, ".html .htm .xml")
	add(sfcLang, ".vue .svelte")
}

// syntaxFor is nil for a file that is not read for comments.
func syntaxFor(name string) *syntax {
	base := path.Base(name)
	switch {
	case base == "Makefile", base == "Dockerfile", base == "Rakefile", base == "Gemfile":
		s := hashLang
		return &s
	}
	return byExt[strings.ToLower(path.Ext(base))]
}

// comment is the comment text on one line.
type comment struct {
	line int // 1-based
	raw  string
	body string // raw without its comment markers
	own  bool   // nothing but the comment is on the line
}

// comments lexes src and returns its comment text line by line.
func comments(s *syntax, src string) []comment {
	var out []comment
	var end, open string // end of the block comment or string we are in
	inString := false
	for n, l := range strings.Split(src, "\n") {
		l = strings.TrimRight(l, "\r")
		start := -1 // where this line's comment text begins
		if end != "" && !inString {
			start = 0
		}
		flush := func(to int) {
			raw := strings.TrimSpace(l[start:to])
			if raw != "" {
				out = append(out, comment{
					line: n + 1, raw: raw, body: body(s, open, raw),
					own: strings.TrimSpace(l[:start]) == "" && strings.TrimSpace(l[to:]) == "",
				})
			}
			start = -1
		}
		for i := 0; i < len(l); {
			switch {
			case inString:
				if l[i] == '\\' && end != "`" {
					i += 2
					continue
				}
				if strings.HasPrefix(l[i:], end) {
					i += len(end)
					inString, end = false, ""
					continue
				}
				i++
				continue
			case end != "":
				if strings.HasPrefix(l[i:], end) {
					i += len(end)
					flush(i)
					end = ""
					continue
				}
				i++
				continue
			}
			boundary := i == 0 || l[i-1] == ' ' || l[i-1] == '\t'
			if b, ok := opens(s, l[i:]); ok && (!s.spaced || boundary) {
				start, open, end = i, b[0], b[1]
				i += len(b[0])
				continue
			}
			if m := lineMarker(s, l[i:]); m != "" && (!s.spaced || boundary) {
				start, open = i, m
				flush(len(l))
				break
			}
			c := l[i]
			if strings.IndexByte(s.quotes, c) >= 0 {
				switch {
				case s.triple && strings.HasPrefix(l[i:], strings.Repeat(string(c), 3)):
					inString, end = true, l[i:i+3]
					i += 3
					continue
				case c == '\'' && s.charQuote && !closesSoon(l[i+1:]):
				case s.wordQuote && !boundary && !strings.ContainsRune("[{(,:=", rune(l[i-1])):
				default:
					inString, end = true, string(c)
				}
			}
			i++
		}
		if start >= 0 {
			flush(len(l))
		}
		// A string that may not run over lines ends here.
		if inString && len(end) == 1 && !strings.Contains(s.multi, end) {
			inString, end = false, ""
		}
	}
	return out
}

func opens(s *syntax, rest string) ([2]string, bool) {
	for _, b := range s.block {
		if strings.HasPrefix(rest, b[0]) {
			return b, true
		}
	}
	return [2]string{}, false
}

func lineMarker(s *syntax, rest string) string {
	for _, m := range s.line {
		if strings.HasPrefix(rest, m) {
			return m
		}
	}
	return ""
}

// closesSoon reports a ' closing within the length of a character
// literal such as '\u{1F600}'.
func closesSoon(rest string) bool {
	i := strings.IndexByte(rest, '\'')
	return i >= 0 && i <= 10 && (i <= 4 || rest[0] == '\\')
}

// body strips the comment markers and their decoration.
func body(s *syntax, open, raw string) string {
	raw = strings.TrimPrefix(raw, open)
	for _, b := range s.block {
		raw = strings.TrimSuffix(raw, b[1])
	}
	cut := " \t"
	if open != "" {
		cut += open[len(open)-1:] // ///, ##, ;;
	}
	return strings.TrimSpace(strings.TrimLeft(raw, cut+"*!"))
}

var (
	// AI! or AI? as a word of its own, first or last in the comment.
	markRE = regexp.MustCompile(`(?i)(?:^ai([!?])(?:\s|$))|(?:(?:^|\s)ai([!?])$)`)
	// AI alone, first or last: context for the next request.
	contextRE = regexp.MustCompile(`(?i)^ai(?:[\s:,]|$)|\sai$`)
)

// maxBlock bounds the lines of the comment block quoted around a marker.
const maxBlock = 20

// marker is one comment that addresses the model.
type marker struct {
	line int
	mark byte // '!', '?', or 0 for context
	raw  string
	text []string // the comment block it is part of
}

func (m marker) key() string { return string(m.mark) + m.raw }

// markers finds the AI comments in a file.
func markers(s *syntax, src string) []marker {
	if !strings.Contains(strings.ToLower(src), "ai") {
		return nil
	}
	cs := comments(s, src)
	var out []marker
	for i, c := range cs {
		var m marker
		if g := markRE.FindStringSubmatch(c.body); g != nil {
			m.mark = (g[1] + g[2])[0]
		} else if !contextRE.MatchString(c.body) {
			continue
		}
		m.line, m.raw = c.line, c.raw
		from, to := i, i
		for c.own && from > 0 && i-from < maxBlock/2 && cs[from-1].own && cs[from-1].line == cs[from].line-1 {
			from--
		}
		for c.own && to+1 < len(cs) && to-i < maxBlock/2 && cs[to+1].own && cs[to+1].line == cs[to].line+1 {
			to++
		}
		for _, b := range cs[from : to+1] {
			m.text = append(m.text, b.raw)
		}
		out = append(out, m)
	}
	return out
}
