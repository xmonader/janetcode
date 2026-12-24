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
			if updatesExpected(Words(seg)) {
				return "", false
			}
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
var testScriptRe = regexp.MustCompile(`(?i)^(run[_-]?)?(all[_-]?)?tests?([_.-]|$)|[_.-]test\.\w+$|[_.-]spec\.\w+$|^manage\.py$`)

// testRunners are the programs that do nothing but run tests, and
// taskRunners those that do when an argument says so.
var (
	testRunners = map[string]bool{"pytest": true, "py.test": true, "tox": true, "nox": true, "jest": true, "vitest": true, "mocha": true,
		"ava": true, "rspec": true, "ctest": true, "phpunit": true, "bats": true, "gotestsum": true}
	taskRunners = map[string]bool{"go": true, "cargo": true, "make": true, "gmake": true, "just": true, "task": true, "npm": true, "pnpm": true,
		"yarn": true, "bun": true, "deno": true, "mvn": true, "mvnw": true, "gradle": true, "gradlew": true, "dotnet": true, "swift": true,
		"zig": true, "mix": true, "rake": true, "bazel": true, "composer": true, "sbt": true}
	testTaskRe = regexp.MustCompile(`(?i)^((unit|integration|e2e|run)[:_-]?)?tests?([:_-].*)?$|^check$|^nextest$|^spec$`)
	// notTestTaskRe matches the tasks named for tests that change them.
	notTestTaskRe = regexp.MustCompile(`(?i)[:_-](update|accept|fix|write|record|regen\w*|clean|deploy|publish)`)
	// buildTaskRe matches the tasks that change nothing but build output.
	buildTaskRe = regexp.MustCompile(`(?i)^(build|compile|vet|typecheck|type-check)$`)
	// manyTasks are the task runners whose arguments are all tasks; the
	// others take one, and its arguments.
	manyTasks = map[string]bool{"make": true, "gmake": true, "just": true, "task": true, "mvn": true, "mvnw": true, "gradle": true,
		"gradlew": true, "rake": true, "sbt": true, "zig": true}
	// taskValueFlags are the task runners' flags whose value is the next
	// argument, for the runners of many tasks and of one.
	taskValueFlags = map[bool]map[string]bool{
		true: {"-C": true, "--directory": true, "-f": true, "--file": true, "--makefile": true, "-I": true, "-x": true, "--exclude-task": true,
			"-p": true, "--project-dir": true, "-pl": true, "--projects": true, "--tests": true, "--justfile": true, "--working-directory": true},
		false: {"-C": true, "--prefix": true, "-w": true, "--workspace": true, "--filter": true, "-F": true, "--cwd": true, "--dir": true,
			"--manifest-path": true, "--config": true, "--color": true, "-Z": true},
	}
	// runValueFlags are the flags of uv run and its like that take a value.
	runValueFlags = map[string]bool{"--with": true, "--with-requirements": true, "--with-editable": true, "--extra": true, "--group": true,
		"--only-group": true, "-p": true, "--python": true, "--package": true, "--project": true, "--env-file": true, "--directory": true}
	// updateFlags have a runner rewrite its expected output.
	updateFlags = map[string]bool{"-u": true, "-update": true, "--update": true, "--updateSnapshot": true, "--update-snapshots": true, "--snapshot-update": true}
	// updateVarRe matches the assignments that do.
	updateVarRe = regexp.MustCompile(`(?i)^([a-z]+_)?(update|regen|regenerate|bless)(_\w*(snap|gold|expect|fixture|baseline)\w*)?=(.*)$`)
	numberRe    = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
)

// testDirScriptRe matches a script that checks things in a directory of
// tests: sh tests/check.sh.
var testDirScriptRe = regexp.MustCompile(`(?i)(^|/)(tests?|spec|e2e)/(run|check|verify|all|main|index)[^/]*$`)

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
			for len(args) > 1 && strings.HasPrefix(args[0], "-") {
				if runValueFlags[args[0]] {
					args = args[1:]
				}
				args = args[1:]
			}
		default:
			return a, args[1:]
		}
	}
	return "", nil
}

// updatesExpected reports whether a command's words have its test runner
// rewrite the output it expects, by a flag or a variable.
func updatesExpected(words []string) bool {
	interprets := slices.ContainsFunc(words, func(w string) bool { return interpreterRe.MatchString(filepath.Base(w)) }) // python -u
	return slices.ContainsFunc(words, func(w string) bool {
		if m := updateVarRe.FindStringSubmatch(w); m != nil {
			return m[4] != "" && m[4] != "0" && m[4] != "false" && m[4] != "no"
		}
		name, value, _ := strings.Cut(w, "=")
		return updateFlags[name] && value != "false" && !(name == "-u" && interprets)
	})
}

// tasksOf are the tasks a task runner was given: go's subcommand, make's
// targets, npm's script. What follows a lone task are its arguments.
func tasksOf(base string, args []string) []string {
	many := manyTasks[base]
	var tasks []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return tasks
		case taskValueFlags[many][a] && !(base == "pnpm" && a == "-w"):
			i++
		case strings.HasPrefix(a, "-"), strings.HasPrefix(a, "+"), numberRe.MatchString(a), many && strings.Contains(a, "="):
		case a == "workspace" && base == "yarn":
			i++
		case !many && base != "go" && (a == "run" || a == "run-script"), base == "deno" && a == "task":
		case isRedirect(a):
			if strings.HasSuffix(a, ">") || strings.HasSuffix(a, "<") {
				i++
			}
		default:
			tasks = append(tasks, a)
			if !many {
				return tasks
			}
		}
	}
	return tasks
}

var redirectRe = regexp.MustCompile(`^(\d*|&)[<>]`)

// isRedirect reports whether a word is a redirection: 2>&1, >out, or a >
// whose file is the next word.
func isRedirect(w string) bool { return redirectRe.MatchString(w) }

// runsTests reports whether a segment runs tests and does nothing else. It
// knows runners by name, and a task runner's tasks by theirs: a segment
// that only mentions a test (`gofmt -w m_test.go`, `sh fix_tests.sh`,
// `npm publish --tag test`) may be changing something.
func runsTests(seg string) bool {
	head, args := runner(seg)
	base := filepath.Base(head)
	switch {
	case updatesExpected(Words(seg)):
		return false
	case taskRunners[base]: // before the interpreters: bun and deno are both
		tasks := tasksOf(base, args)
		tests := 0
		for _, t := range tasks {
			switch {
			case testTaskRe.MatchString(t) && !notTestTaskRe.MatchString(t):
				tests++
			case !buildTaskRe.MatchString(t):
				return interpreterRe.MatchString(base) && interpretsTests(args)
			}
		}
		return tests > 0
	case interpreterRe.MatchString(base) || base == "sh" || base == "bash":
		return interpretsTests(args)
	case base == "coverage":
		return coversTests(args)
	case testRunners[base]:
		return true
	case strings.Contains(head, "/"):
		return isTestScript(head)
	}
	return false
}

// coversTests reports whether coverage's arguments run tests: coverage run
// -m pytest, coverage run test_ini.py.
func coversTests(args []string) bool {
	if len(args) == 0 || args[0] != "run" {
		return false
	}
	if i := slices.Index(args, "-m"); i > 0 {
		return interpretsTests(args[i:])
	}
	return interpretsTests(args[1:])
}

// interpretsTests reports whether an interpreter's arguments run tests:
// python -m pytest, python test_ini.py, node --test, sh run_tests.sh.
func interpretsTests(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-m":
			if i+1 >= len(args) {
				return false
			}
			mod := args[i+1]
			return testRunners[mod] || mod == "unittest" || mod == "coverage" && coversTests(args[i+2:]) ||
				strings.Contains(mod, ".") && isTestScript(strings.ReplaceAll(mod, ".", "/")+".py")
		case a == "-W" || a == "-X": // python's, with a value
			i++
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
// and nothing the replay needs, the tree having been built already. A task
// of another name (deploy, publish, run) may do anything.
func buildsOnly(seg string) bool {
	head, args := runner(seg)
	base := filepath.Base(head)
	if !taskRunners[base] {
		return base == "tsc"
	}
	tasks := tasksOf(base, args)
	return len(tasks) > 0 && !slices.ContainsFunc(tasks, func(t string) bool { return !buildTaskRe.MatchString(t) })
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
