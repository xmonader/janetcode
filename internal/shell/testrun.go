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
	// Between runs joined by anything but &&, only the last is known to
	// have passed: the line's status is its.
	loose := strings.ContainsAny(strings.ReplaceAll(stripQuoted(line), "&&", ""), ";\n")
	for _, seg := range segments(line, false) {
		seg = strings.TrimSpace(seg)
		switch {
		case seg == "":
		case isShellSetup(seg):
			keep = append(keep, seg)
		case runsTests(seg):
			if tests && loose {
				keep = slices.DeleteFunc(keep, func(k string) bool { return !isShellSetup(k) })
			}
			tests = true
			keep = append(keep, seg)
		case !buildsOnly(seg) && !safeSegment(seg, 0):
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

// testRunners are the programs that do nothing but run tests, and
// taskRunners those that do when an argument says so.
var (
	testRunners = map[string]bool{"pytest": true, "py.test": true, "tox": true, "nox": true, "jest": true, "vitest": true, "mocha": true,
		"ava": true, "rspec": true, "ctest": true, "phpunit": true, "bats": true, "gotestsum": true}
	taskRunners = map[string]bool{"go": true, "cargo": true, "make": true, "gmake": true, "just": true, "task": true, "npm": true, "pnpm": true,
		"yarn": true, "bun": true, "deno": true, "mvn": true, "mvnw": true, "gradle": true, "gradlew": true, "dotnet": true, "swift": true,
		"zig": true, "mix": true, "rake": true, "bazel": true, "composer": true, "sbt": true}
	testTaskRe = regexp.MustCompile(`(?i)^((unit|integration|e2e|run)[:_-]?)?tests?([:_-].*)?$|^check$|^nextest$|^spec$`)
	// updateFlags have a runner rewrite its expected output.
	updateFlags = map[string]bool{"-u": true, "-update": true, "--update": true, "--updateSnapshot": true, "--update-snapshots": true, "--snapshot-update": true}
	numberRe    = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
)

// testDirScriptRe matches a script that checks things in a directory of
// tests: sh tests/check.sh.
var testDirScriptRe = regexp.MustCompile(`(?i)(^|/)(tests?|spec|e2e)/(run|check|verify|all|main)[^/]*$`)

func isTestScript(p string) bool {
	return testScriptRe.MatchString(filepath.Base(p)) || testDirScriptRe.MatchString(filepath.ToSlash(p))
}

// runner is the program a segment runs and its arguments, past
// assignments and the programs that only start another (env, timeout,
// npx, uv run).
func runner(seg string) (string, []string) {
	args, _ := commandArgs(seg)
	for len(args) > 0 {
		a := args[0]
		switch base := filepath.Base(a); {
		case strings.Contains(a, "=") && !strings.HasPrefix(a, "-"), headWrappers[base], base == "timeout", base == "npx", base == "bunx",
			strings.HasPrefix(a, "-"), numberRe.MatchString(a):
			args = args[1:]
		case (base == "uv" || base == "poetry" || base == "pipenv" || base == "hatch" || base == "pdm") && len(args) > 1 && args[1] == "run",
			base == "bundle" && len(args) > 1 && args[1] == "exec":
			args = args[2:]
		default:
			return a, args[1:]
		}
	}
	return "", nil
}

// runsTests reports whether a segment runs tests and changes none. It
// knows runners by name: a segment that only mentions a test (`gofmt -w
// m_test.go`, `sh fix_tests.sh`, `patch < test.patch`) may be changing it.
func runsTests(seg string) bool {
	head, args := runner(seg)
	base := filepath.Base(head)
	switch {
	case interpreterRe.MatchString(base) || base == "sh" || base == "bash":
		return interpretsTests(args)
	case slices.ContainsFunc(args, func(a string) bool { return updateFlags[a] }):
		return false
	case testRunners[base]:
		return true
	case taskRunners[base]:
		return slices.ContainsFunc(args, testTaskRe.MatchString)
	case strings.Contains(head, "/"):
		return isTestScript(head)
	}
	return false
}

// interpretsTests reports whether an interpreter's arguments run tests:
// python -m pytest, python test_ini.py, node --test, sh run_tests.sh.
func interpretsTests(args []string) bool {
	for i, a := range args {
		switch {
		case a == "-m":
			return i+1 < len(args) && (testRunners[args[i+1]] || args[i+1] == "unittest")
		case strings.HasPrefix(a, "--test"):
			return true
		case !strings.HasPrefix(a, "-"):
			return isTestScript(a) && (filepath.Base(a) != "manage.py" || slices.Contains(args[i+1:], "test"))
		case slices.Contains(evalFlags, a) || strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "-pi"):
			return false
		}
	}
	return false
}

// buildsOnly reports whether a segment builds, by a task runner: no edit,
// and nothing the replay needs, the tree having been built already.
func buildsOnly(seg string) bool {
	head, _ := runner(seg)
	return taskRunners[filepath.Base(head)] || filepath.Base(head) == "tsc"
}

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
