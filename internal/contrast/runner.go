package contrast

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/shell"
)

// runner is how one of the project's own commands runs tests: where, with
// what environment, and the words that start the runner.
type runner struct {
	// name is go, pytest, jest, vitest or node.
	name string
	// dir is the directory a leading cd moved to, "" for the root.
	dir string
	// invoke is the runner with the options a narrowed run keeps.
	invoke string
	// python is the interpreter pytest runs under.
	python string
}

// under is a root-relative path as seen from the runner's directory.
func (r runner) under(rel string) (string, bool) {
	if r.dir == "" {
		return rel, true
	}
	if rel == r.dir {
		return ".", true
	}
	return strings.CutPrefix(rel, r.dir+"/")
}

// line is cmd run from the runner's directory.
func (r runner) line(cmd string) string {
	if r.dir == "" {
		return cmd
	}
	return "cd " + quote(r.dir) + " && " + cmd
}

var plainRe = regexp.MustCompile(`^[A-Za-z0-9_./:=@,+-]+$`)

func quote(s string) string {
	if plainRe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var assignRe = regexp.MustCompile(`^[A-Za-z_]\w*=`)

// runnersIn finds the test runs of lang in a command line. Only runs
// joined to plain cd's by && are read: anything cleverer is not guessed at.
func runnersIn(command, lang string, read func(string) []byte) []runner {
	var out []runner
	dir := ""
	for _, seg := range strings.Split(command, "&&") {
		w := shell.Words(strings.TrimSpace(seg))
		if len(w) == 2 && w[0] == "cd" {
			d := path.Clean(path.Join(dir, w[1]))
			if path.IsAbs(w[1]) || d == ".." || strings.HasPrefix(d, "../") {
				return out
			}
			dir = strings.TrimPrefix(d, ".")
			continue
		}
		env := ""
		for len(w) > 0 && assignRe.MatchString(w[0]) {
			k, v, _ := strings.Cut(w[0], "=")
			env, w = env+k+"="+quote(v)+" ", w[1:]
		}
		if len(w) == 0 {
			continue
		}
		var r runner
		ok := false
		switch lang {
		case Go:
			r, ok = goRunner(w)
		case Python:
			r, ok = pytestRunner(w)
		case JS:
			r, ok = jsRunner(w, dir, read)
		}
		if ok {
			r.dir, r.invoke = dir, env+r.invoke
			out = append(out, r)
		}
	}
	return out
}

func goRunner(w []string) (runner, bool) {
	if len(w) < 2 || w[0] != "go" || w[1] != "test" {
		return runner{}, false
	}
	r := runner{name: Go, invoke: "go test"}
	for i, a := range w {
		switch {
		case a == "-tags" && i+1 < len(w):
			r.invoke += " -tags " + quote(w[i+1])
		case strings.HasPrefix(a, "-tags="):
			r.invoke += " " + quote(a)
		}
	}
	return r, true
}

var pythonRe = regexp.MustCompile(`^(?:.*/)?python(?:3(?:\.\d+)?)?$`)

func pytestRunner(w []string) (runner, bool) {
	switch {
	case len(w) >= 3 && pythonRe.MatchString(w[0]) && w[1] == "-m" && w[2] == "pytest":
		return runner{name: "pytest", invoke: quote(w[0]) + " -m pytest", python: quote(w[0])}, true
	case path.Base(w[0]) == "pytest" || path.Base(w[0]) == "py.test":
		// The interpreter beside it, else the one the script names.
		python := `$(head -n1 "$(command -v ` + quote(w[0]) + `)" | sed 's/^#!//')`
		if strings.Contains(w[0], "/") {
			python = quote(path.Join(path.Dir(w[0]), "python"))
		}
		return runner{name: "pytest", invoke: quote(w[0]), python: python}, true
	}
	return runner{}, false
}

// jsRunner reads jest, vitest and node --test, straight or through npx and
// the package's test script. The installed binary is run, so that nothing
// is fetched.
func jsRunner(w []string, dir string, read func(string) []byte) (runner, bool) {
	switch {
	case len(w) >= 2 && (w[0] == "npm" || w[0] == "pnpm" || w[0] == "yarn") && (w[1] == "test" || w[1] == "t" || len(w) >= 3 && w[1] == "run" && w[2] == "test"):
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if read == nil || json.Unmarshal(read(path.Join(dir, "package.json")), &pkg) != nil {
			return runner{}, false
		}
		s := strings.TrimSpace(pkg.Scripts["test"])
		if strings.ContainsAny(s, "&|;$<>`(") {
			return runner{}, false
		}
		sw := shell.Words(s)
		if len(sw) == 0 || sw[0] == "npm" || sw[0] == "pnpm" || sw[0] == "yarn" {
			return runner{}, false
		}
		return jsRunner(sw, dir, read)
	case len(w) >= 2 && (w[0] == "npx" || w[0] == "yarn" || w[0] == "pnpm"):
		rest := w[1:]
		for len(rest) > 1 && (rest[0] == "exec" || rest[0] == "--no-install" || rest[0] == "--no") {
			rest = rest[1:]
		}
		if rest[0] == "node" {
			return runner{}, false
		}
		return jsRunner(rest, dir, read)
	case w[0] == "node":
		// The options before --test load things, as --import tsx does;
		// the ones after it narrow or report and are dropped.
		at := -1
		for i, a := range w {
			if a == "--test" {
				at = i
				break
			}
		}
		if at < 0 {
			return runner{}, false
		}
		invoke := "node"
		for i := 1; i < at; i++ {
			a := w[i]
			switch {
			case (a == "--import" || a == "--require" || a == "--loader" || a == "-r") && i+1 < at:
				invoke += " " + a + " " + quote(w[i+1])
				i++
			case strings.HasPrefix(a, "--"):
				invoke += " " + quote(a)
			default:
				return runner{}, false
			}
		}
		return runner{name: "node", invoke: invoke + " --test --test-reporter=tap"}, true
	case path.Base(w[0]) == "jest":
		// --ci: a missing snapshot fails rather than being written.
		return runner{name: "jest", invoke: "CI=1 NO_COLOR=1 node_modules/.bin/jest --ci --no-cache --runTestsByPath"}, true
	case path.Base(w[0]) == "vitest":
		return runner{name: "vitest", invoke: "CI=1 NO_COLOR=1 node_modules/.bin/vitest run"}, true
	}
	return runner{}, false
}

var (
	pyPassedRe     = regexp.MustCompile(`\b(\d+) passed\b`)
	pySkippedRe    = regexp.MustCompile(`\b\d+ (skipped|xfailed|xpassed|deselected)\b`)
	jestPassedRe   = regexp.MustCompile(`(?m)^Tests:\s+(\d+) passed`)
	vitestPassedRe = regexp.MustCompile(`(?m)^\s*Tests\s+(\d+) passed`)
	jsSkippedRe    = regexp.MustCompile(`(?m)^(Tests:?\s.*\b\d+ (skipped|todo)\b)`)
	nodePassRe     = regexp.MustCompile(`(?m)^# pass (\d+)$`)
	nodeSkipRe     = regexp.MustCompile(`(?m)^# (skipped|todo) [1-9]`)
)

// passed reports whether a run that exited 0 really ran the tests. A
// runner that found nothing, or skipped what it was asked for, says
// nothing about the code.
func (p Plan) passed(out string) bool {
	some := func(re *regexp.Regexp, atLeast int) bool {
		m := re.FindStringSubmatch(out)
		if m == nil {
			return false
		}
		n, _ := strconv.Atoi(m[1])
		return n >= atLeast
	}
	switch p.runner.name {
	case Go:
		for _, n := range p.names {
			if !strings.Contains(out, "--- PASS: "+n+" (") {
				return false
			}
		}
		return true
	case "pytest":
		return some(pyPassedRe, 1) && !pySkippedRe.MatchString(out)
	case "jest":
		return some(jestPassedRe, 1) && !jsSkippedRe.MatchString(out)
	case "vitest":
		return some(vitestPassedRe, 1) && !jsSkippedRe.MatchString(out)
	case "node":
		return some(nodePassRe, 1) && !nodeSkipRe.MatchString(out)
	}
	return false
}
