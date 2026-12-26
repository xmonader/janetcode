package contrast

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
)

// goFile is a Go file's declarations printed without comments: its tests
// by name, and everything else but the imports.
type goFile struct {
	tests map[string]string
	other string
}

func (g goFile) all() string {
	var names []string
	for n := range g.tests {
		names = append(names, n)
	}
	s := g.other
	for _, n := range sortedUnique(names) {
		s += g.tests[n]
	}
	return s
}

var goTestName = regexp.MustCompile(`^(Test|Fuzz)($|[^a-z])`)

func parseGo(src []byte) (goFile, bool) {
	g := goFile{tests: map[string]string{}}
	if len(src) == 0 {
		return g, true
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return g, false
	}
	var other strings.Builder
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			// An import added for a new test is not a change to old ones.
			continue
		}
		var b strings.Builder
		if printer.Fprint(&b, fset, d) != nil {
			return g, false
		}
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && goTestName.MatchString(fd.Name.Name) && fd.Name.Name != "TestMain" {
			g.tests[fd.Name.Name] = b.String()
			continue
		}
		other.WriteString(b.String() + "\n")
	}
	g.other = other.String()
	return g, true
}

// changedTests are the names in after that are new or read differently,
// leaving out one that is only another test under a new name.
func changedTests(before, after map[string]string) []string {
	gone := map[string]bool{}
	for n, body := range before {
		if _, ok := after[n]; !ok {
			gone[strings.ReplaceAll(body, n, "\x00")] = true
		}
	}
	var out []string
	for n, body := range after {
		if old, ok := before[n]; ok && old == body || !ok && gone[strings.ReplaceAll(body, n, "\x00")] {
			continue
		}
		out = append(out, n)
	}
	return sortedUnique(out)
}

// goPlan narrows `go test` to the changed test functions. When something
// else the tests share changed too — a helper, a table, testdata — the
// packages' tests all run, so that an old test the change does show up in
// is not missed.
func (p *Plan) goPlan(tests, data []File) bool {
	var names, dirs []string
	wide := false
	for _, f := range tests {
		if !strings.HasSuffix(f.Rel, "_test.go") {
			return false
		}
		if !f.Exists {
			continue
		}
		before, ok := parseGo(f.Before)
		after, ok2 := parseGo(f.After)
		if !ok || !ok2 {
			return false
		}
		if f.Existed && before.other != after.other {
			wide = true
			dirs = append(dirs, path.Dir(f.Rel))
		}
		if changed := changedTests(before.tests, after.tests); len(changed) > 0 {
			names = append(names, changed...)
			dirs = append(dirs, path.Dir(f.Rel))
		}
	}
	for _, f := range data {
		pkg, _, ok := strings.Cut("/"+f.Rel, "/testdata/")
		if !ok {
			return false
		}
		wide = true
		dirs = append(dirs, path.Clean("./"+strings.TrimPrefix(pkg, "/")))
	}
	if len(names) == 0 {
		return false
	}
	names = sortedUnique(names)
	var pkgs []string
	for _, d := range sortedUnique(dirs) {
		rel, ok := p.runner.under(d)
		if !ok {
			return false
		}
		pkgs = append(pkgs, quote("./"+strings.TrimPrefix(rel, ".")))
	}
	cmd := p.runner.invoke + " -v -count=1"
	if !wide {
		cmd += " -run " + quote("^("+strings.Join(names, "|")+")$")
	}
	p.Command = p.runner.line(cmd + " " + strings.Join(pkgs, " "))
	p.Tests, p.names = names, names
	return true
}

var (
	pyDefRe   = regexp.MustCompile(`^(?:async\s+)?def\s+(test\w*)\s*\(`)
	pyClassRe = regexp.MustCompile(`^class\s+(\w+)`)
)

// pyTests splits a test module into its tests, by node id without the
// file, and everything else.
func pyTests(src []byte) (tests map[string]string, other string) {
	tests = map[string]string{}
	lines := strings.Split(code(Python, src), "\n")
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " \t")) }
	type class struct {
		name string
		at   int
	}
	var classes []class
	var pending, rest []string
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t, at := strings.TrimSpace(l), indent(l)
		if t == "" {
			continue
		}
		if len(pending) == 0 {
			for len(classes) > 0 && at <= classes[len(classes)-1].at {
				classes = classes[:len(classes)-1]
			}
		}
		if m := pyClassRe.FindStringSubmatch(t); m != nil {
			classes = append(classes, class{m[1], at})
			rest, pending = append(append(rest, pending...), l), nil
			continue
		}
		m := pyDefRe.FindStringSubmatch(t)
		if m == nil {
			// A decorator and the lines it runs over belong to what follows.
			if strings.HasPrefix(t, "@") || len(pending) > 0 && (at > indent(pending[0]) || strings.IndexAny(t, ")]}") == 0) {
				pending = append(pending, l)
			} else {
				rest, pending = append(append(rest, pending...), l), nil
			}
			continue
		}
		block := append(pending, l)
		pending = nil
		for i+1 < len(lines) {
			n := lines[i+1]
			if strings.TrimSpace(n) != "" && indent(n) <= at && !strings.HasPrefix(strings.TrimSpace(n), ")") {
				break
			}
			block = append(block, n)
			i++
		}
		id := m[1]
		for j := len(classes) - 1; j >= 0; j-- {
			id = classes[j].name + "::" + id
		}
		tests[id] = strings.Join(block, "\n")
	}
	return tests, strings.Join(append(rest, pending...), "\n")
}

var pyImportRe = regexp.MustCompile(`(?m)^(?:import |from \S+ import ).*$`)

// pytestPlan narrows pytest to the changed test functions, or to the whole
// changed files when something they share changed too.
func (p *Plan) pytestPlan(tests, data []File) bool {
	if len(data) > 0 {
		return false
	}
	var ids, shown []string
	changed := false
	for _, f := range tests {
		base := path.Base(f.Rel)
		if !f.Exists || !strings.HasPrefix(base, "test_") && !strings.HasSuffix(base, "_test.py") {
			continue
		}
		rel, ok := p.runner.under(f.Rel)
		if !ok {
			return false
		}
		before, restBefore := pyTests(f.Before)
		after, restAfter := pyTests(f.After)
		names := changedTests(before, after)
		changed = changed || len(names) > 0
		switch {
		case f.Existed && pyImportRe.ReplaceAllString(restBefore, "") != pyImportRe.ReplaceAllString(restAfter, ""):
			ids, shown = append(ids, quote(rel)), append(shown, f.Rel)
		default:
			for _, n := range names {
				ids, shown = append(ids, quote(rel+"::"+n)), append(shown, f.Rel+"::"+n)
			}
		}
	}
	if !changed {
		return false
	}
	p.Command = p.runner.line("PYTHONDONTWRITEBYTECODE=1 " + p.runner.invoke + " -p no:cacheprovider " + strings.Join(ids, " "))
	p.Tests = shown
	return true
}

var jsTestRe = regexp.MustCompile(`(?:[._](?:test|spec)\.[cm]?[jt]sx?$)|(?:(?:^|/)(?:__tests__|tests?)/)`)

// jsPlan narrows the runner to the changed test files. File level is as
// far as it goes: a name pattern that matches nothing reads as a pass.
func (p *Plan) jsPlan(tests, data []File) bool {
	// A snapshot or fixture that changed may be what an unchanged test
	// sees the change through.
	if len(data) > 0 {
		return false
	}
	var files, shown []string
	for _, f := range tests {
		if !f.Exists || !jsTestRe.MatchString(f.Rel) || f.Existed && code(JS, f.Before) == code(JS, f.After) {
			continue
		}
		rel, ok := p.runner.under(f.Rel)
		if !ok {
			return false
		}
		files, shown = append(files, quote(rel)), append(shown, f.Rel)
	}
	if len(files) == 0 || slices.ContainsFunc(tests, func(f File) bool { return !jsTestRe.MatchString(f.Rel) }) {
		return false
	}
	p.Command = p.runner.line(p.runner.invoke + " " + strings.Join(files, " "))
	p.Tests = shown
	return true
}
