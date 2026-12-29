// Package contrast asks whether the tests a turn added or changed say
// anything about the turn: it runs them against the code as it was before
// the turn, keeping the new test files. Tests that pass there too do not
// demonstrate the change.
//
// Everything here errs towards silence. It answers only when it can name
// the tests, narrow a command the project already runs to them, see them
// pass on the new code in a throwaway copy, and see them pass again in the
// same copy with the source put back. A test that does not compile or
// import on the old code fails there, which is the good case.
package contrast

import (
	"context"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/xmonader/janetcode/internal/difffuzz"
	"github.com/xmonader/janetcode/internal/project"
	"github.com/xmonader/janetcode/internal/shell"
)

// File is one file the turn changed, relative to the root with slashes.
type File struct {
	Rel             string
	Before, After   []byte
	Existed, Exists bool
}

// Languages a command can be narrowed for.
const (
	Go     = "go"
	Python = "python"
	JS     = "js"
)

// Plan is what to run and what to put back.
type Plan struct {
	Lang string
	// Command runs only the new or changed tests, from the root.
	Command string
	// Tests are what the command runs, as the user is told: test names,
	// or files where the runner is not narrowed further.
	Tests []string
	// Source are the files to put back as they were: everything the turn
	// changed that is not a test.
	Source []File

	runner runner
	// names are the Go tests that must each be seen passing.
	names []string
	// files are the changed test files, scanned by the guards.
	files []File
}

var (
	// asksTestsRe and movesRe are requests whose tests are meant to pass
	// on the old code: tests written for behaviour that is already there,
	// and code moved about. askedRe is a request that also wants something
	// to behave differently.
	asksTestsRe = regexp.MustCompile(`(?i)\b(characteri[sz]ation|test coverage|coverage|(add|write|improve|more|backfill)\b[^.\n]{0,30}\btests?\b)`)
	movesRe     = regexp.MustCompile(`(?i)\b(rename\w*|move[sd]?|moving|reorgani[sz]\w*|split\w*|no behaviou?r(al)? change)\b`)
	askedRe     = regexp.MustCompile(`(?i)\b(fix\w*|bugs?|implement\w*|features?|support\w*|should|must|instead|wrong\w*|broken|fails?|crash\w*)\b`)
)

// Preserving reports a task whose tests are expected to pass on the code
// before it: a refactor or an optimisation, a move or rename, or a request
// for tests alone.
func Preserving(task string) bool {
	if difffuzz.BehaviourPreserving(task) {
		return true
	}
	return (movesRe.MatchString(task) || asksTestsRe.MatchString(task)) && !askedRe.MatchString(task)
}

// Select picks the tests the turn added or changed and narrows one of the
// commands to them. The commands are tried in order. ok is false, with no
// reason given, whenever there is nothing that can be said for certain: no
// tests changed, no source changed in substance, tests in more than one
// language or one not handled, or no command that can be narrowed. read
// returns a file of the current tree, for package.json.
func Select(files []File, commands []string, read func(rel string) []byte) (Plan, bool) {
	var p Plan
	var tests, data []File
	for _, f := range files {
		switch {
		case !project.IsTestFile(f.Rel):
			p.Source = append(p.Source, f)
		case langOf(f.Rel) == "":
			data = append(data, f)
		default:
			tests = append(tests, f)
		}
	}
	if len(tests) == 0 || len(p.Source) == 0 {
		return Plan{}, false
	}
	p.Lang = langOf(tests[0].Rel)
	for _, f := range tests {
		if langOf(f.Rel) != p.Lang {
			return Plan{}, false
		}
	}
	if !slices.ContainsFunc(p.Source, func(f File) bool { return langOf(f.Rel) == p.Lang && substantial(f) }) {
		return Plan{}, false
	}
	p.files = tests
	for _, c := range commands {
		for _, r := range runnersIn(c, p.Lang, read) {
			p.runner = r
			ok := false
			switch p.Lang {
			case Go:
				ok = p.goPlan(tests, data)
			case Python:
				ok = p.pytestPlan(tests, data)
			case JS:
				ok = p.jsPlan(tests, data)
			}
			if ok {
				return p, true
			}
		}
	}
	return Plan{}, false
}

// Run runs one shell command in the copy and reports whether it exited 0.
type Run func(ctx context.Context, command string) (ok bool, output string)

// Check runs the plan in dir, a throwaway copy of the tree at root as it
// is now. It reports true when the tests pass there and pass again with
// the source put back. revert puts p.Source back in dir.
func Check(ctx context.Context, p Plan, root, dir string, run Run, revert func() error) bool {
	if shared(ctx, p, root, dir, run) {
		return false
	}
	cmd := shell.MovePaths(p.Command, root, dir)
	if ok, out := run(ctx, cmd); !ok || !p.passed(out) || ctx.Err() != nil {
		return false
	}
	if revert() != nil {
		return false
	}
	ok, out := run(ctx, cmd)
	return ok && ctx.Err() == nil && p.passed(out)
}

// langOf is the language of a source or test file, "" for anything else.
func langOf(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".go":
		return Go
	case ".py":
		return Python
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return JS
	}
	return ""
}

// substantial reports whether a source file's change is more than comments
// and layout.
func substantial(f File) bool {
	if f.Existed != f.Exists {
		return true
	}
	if langOf(f.Rel) == Go {
		a, aok := parseGo(f.Before)
		b, bok := parseGo(f.After)
		if aok && bok {
			return a.all() != b.all()
		}
	}
	return code(langOf(f.Rel), f.Before) != code(langOf(f.Rel), f.After)
}

// code is a file's lines without blank and whole-comment ones, trailing
// space trimmed.
func code(lang string, src []byte) string {
	mark := "//"
	if lang == Python {
		mark = "#"
	}
	var b strings.Builder
	for _, l := range strings.Split(string(src), "\n") {
		l = strings.TrimRight(l, " \t\r")
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, mark) {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func sortedUnique(s []string) []string {
	sort.Strings(s)
	return slices.Compact(s)
}
