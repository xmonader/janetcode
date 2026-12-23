package shell

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// shellSetup are the commands that change the shell a later command runs
// in and nothing else.
var shellSetup = map[string]bool{"cd": true, "pushd": true, "popd": true, "export": true, "unset": true, "source": true, ".": true, "set": true, "ulimit": true}

// TestRunOf is the part of a command line that runs tests, for running
// them again in a tree the whole line has already been run in: the test
// runs and the shell setup before them, without what changed files
// (`sed -i ... && go test ./...`, `git apply x.patch && pytest`), which a
// second run would change again or fail on. A line that changes nothing
// comes back as it is. ok is false when the line runs no test, or changes
// files in a form that cannot be taken apart (a subshell, a loop, a
// here-document).
func TestRunOf(line string) (cmd string, ok bool) {
	var keep []string
	tests, changes := false, false
	for _, seg := range segments(line, false) {
		seg = strings.TrimSpace(seg)
		switch {
		case seg == "":
		case isShellSetup(seg):
			keep = append(keep, seg)
		case strings.HasPrefix(seg, "git "):
			// Its "checkout" reads as a check, and the copy is no repository.
			changes = changes || !safeSegment(seg, 0)
		case editsByScript(seg):
			changes = true
		case segmentChecks(seg):
			tests = tests || IsTestRun(seg) || checksTestFile(seg)
			keep = append(keep, seg)
		case !safeSegment(seg, 0):
			changes = true
		}
	}
	if !tests {
		return "", false
	}
	if !changes {
		return line, true
	}
	if compound(line) {
		return "", false
	}
	return strings.Join(keep, " && "), true
}

// testScriptRe matches the name of a script that is a test or runs them.
var testScriptRe = regexp.MustCompile(`(?i)^(run[_-]?)?(all[_-]?)?tests?([_.-]|$)|[_-]test\.\w+$|[_.-]spec\.\w+$|^manage\.py$`)

// editsByScript reports whether a segment has an interpreter do something
// other than run tests: `perl -pi -e s/6/5/ m_test.go` and `python3
// fix_tests.py` name tests as what they change.
func editsByScript(seg string) bool {
	args, _ := commandArgs(seg)
	if len(args) == 0 || !interpreterRe.MatchString(filepath.Base(args[0])) {
		return false
	}
	for _, a := range args[1:] {
		switch {
		case a == "-m" || a == "test" || strings.HasPrefix(a, "--test"): // python -m pytest, bun test, node --test
			return false
		case !strings.HasPrefix(a, "-"):
			name := filepath.Base(a)
			return !testScriptRe.MatchString(name)
		case slices.Contains(evalFlags, a) || strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "-pi"):
			return true
		}
	}
	return false
}

// checksTestFile reports whether a check runs a file named for tests
// (`python test_ini.py`), which IsTestRun's whole words miss.
func checksTestFile(seg string) bool { return strings.Contains(strings.ToLower(seg), "test") }

// isShellSetup reports whether a segment only sets up the shell: one of
// shellSetup, or assignments alone.
func isShellSetup(seg string) bool {
	words := Words(seg)
	if len(words) == 0 {
		return false
	}
	if shellSetup[filepath.Base(words[0])] {
		return true
	}
	for _, w := range words {
		if i := strings.IndexByte(w, '='); i <= 0 || strings.HasPrefix(w, "-") {
			return false
		}
	}
	return true
}

// compound reports whether a line has a form whose parts cannot be run one
// after the other: a subshell or group, a loop or condition, an ||, a
// here-document.
func compound(line string) bool {
	plain := stripQuoted(line)
	if strings.ContainsAny(plain, "(){}`") || strings.Contains(plain, "||") || strings.Contains(plain, "<<") {
		return true
	}
	for _, seg := range segments(line, false) {
		if w := Words(seg); len(w) > 0 {
			switch w[0] {
			case "if", "for", "while", "until", "case", "select", "function", "!":
				return true
			}
		}
	}
	return false
}
