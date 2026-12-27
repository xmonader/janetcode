package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// commandText is a command line with its here-documents taken out when
// they are only text: the source file `cat > main.go <<'EOF'` writes, a
// commit message, the Python `python3 - <<'EOF'` reads. Judging those line
// by line as commands refused a chapter that said `shutdown()` as powering
// the machine off.
//
// The text is dropped only when every command on the line is one known
// not to hand text to a shell. The ways of running it (an option that
// takes a value, a wrapper, a file written here and started through
// another program) are too many to list; anything unrecognized keeps the
// line whole, and every line of the text is judged.
//
// Python that cannot start anything is the one exception to "every
// command": see pythonData.
//
// It is applied once, to the whole line. A substitution's body is never
// asked about alone: `bash -c "$(cat <<'EOF' …)"` holds a harmless cat.
func commandText(command string) string {
	stripped := StripHeredocs(command)
	if stripped == command || functionDef.MatchString(stripped) {
		return command // a function can give a listed name another meaning
	}
	lines := []string{stripped}
	for i := 0; i < len(lines); i++ {
		if i >= 64 {
			return command
		}
		lines = append(lines, substitutions(lines[i])...)
		for _, seg := range Segments(lines[i]) {
			if !leavesTextAlone(Words(seg), stripped, command) {
				if _, ok := pythonData(command); ok {
					return stripped
				}
				return command
			}
		}
	}
	return stripped
}

// textCommands read, write or print text and start nothing.
var textCommands = map[string]bool{
	"cat": true, "tee": true, "head": true, "tail": true, "grep": true, "wc": true, "diff": true, "cmp": true,
	"cut": true, "tr": true, "uniq": true, "nl": true, "ls": true, "stat": true, "file": true, "echo": true, "printf": true,
	"cd": true, "pwd": true, "mkdir": true, "rmdir": true, "rm": true, "cp": true, "mv": true, "touch": true,
	"sleep": true, "true": true, "false": true, "set": true, "which": true, "date": true,
	"jq": true, "sha256sum": true, "md5sum": true, "gofmt": true,
}

// textSubcommands are the subcommands of larger tools that qualify.
var textSubcommands = map[string][]string{
	"git":   {"add", "commit", "status", "log", "show", "diff", "tag", "init"},
	"go":    {"build", "vet", "test", "fmt", "mod", "doc", "version"},
	"cargo": {"build", "check", "test", "fmt", "clippy"},
}

// safeAssignments may stand before a command; others (BASH_ENV, PAGER,
// PATH) can change what it starts.
var safeAssignments = regexp.MustCompile(`^(PYTHONPATH|PYTHONDONTWRITEBYTECODE|GOOS|GOARCH|CGO_ENABLED|LC_ALL|LANG)=`)

var assignment = regexp.MustCompile(`^[A-Za-z_]\w*=`)

// startsProcesses finds a program that can start others: text that is
// Python to python3 may still be a command line to os.system.
var startsProcesses = regexp.MustCompile(`subprocess|system|popen|exec|spawn|pty|import_module|__import__`)

var functionDef = regexp.MustCompile(`\w\s*\(\s*\)|\bfunction\s`)

// steeringVar names variables that decide what a later command starts.
var steeringVar = regexp.MustCompile(`^(PATH|ENV|BASH_ENV|SHELL|IFS|PAGER|EDITOR|VISUAL|LD_\w*|GIT_\w*|GO\w*|CARGO\w*|RUST\w*|PYTHON\w*)=`)

// gitConfigFiles are files that tell git what to start.
var gitConfigFiles = regexp.MustCompile(`hooks|\.husky|pre-commit|\.git/|\.gitconfig|\.gitattributes`)

// buildFlags are the go and cargo flags that name no program to run;
// -exec, -toolexec, --config and whatever is added later are not here.
var buildFlags = regexp.MustCompile(`^--?(v|race|short|cover|json|failfast|count|run|timeout|tags|o|p|release|quiet|q|workspace|all|all-targets|check|lib|bins)(=.*)?$`)

// sedPrints is a sed script that only prints lines by number.
var sedPrints = regexp.MustCompile(`^[0-9,$;p ]+$`)

var (
	scriptOnHeredocLine = regexp.MustCompile(`(?m)^.*(<<.*\.py\b|\.py\b.*<<)`)
	scriptInPipeOrGroup = regexp.MustCompile(`\|[^;&|]*\.py\b|(^|[\n;&|])\s*\(`)
)

var plainDuration = regexp.MustCompile(`^[0-9.]+[smh]?$`)

// leavesTextAlone reports whether one command is known not to run the
// here-document's text. stripped is the line without the text, command
// the line with it.
func leavesTextAlone(words []string, stripped, command string) bool {
	if len(words) == 1 && assignment.MatchString(words[0]) {
		return !steeringVar.MatchString(words[0])
	}
	for len(words) > 0 && safeAssignments.MatchString(words[0]) {
		words = words[1:]
	}
	if len(words) == 0 {
		return true
	}
	switch name, args := path.Base(words[0]), words[1:]; {
	case words[0] != name && words[0] != "/bin/"+name && words[0] != "/usr/bin/"+name:
		return false // a file called cat is not cat
	case name == "sudo" || name == "doas":
		return len(args) > 0 && textCommands[args[0]]
	case name == "timeout":
		return len(args) > 1 && plainDuration.MatchString(args[0]) && leavesTextAlone(args[1:], stripped, command)
	case name == "sed":
		return len(args) >= 2 && args[0] == "-n" && sedPrints.MatchString(args[1]) &&
			!slices.ContainsFunc(args[2:], func(a string) bool { return strings.HasPrefix(a, "-") })
	case name == "printf":
		return len(args) > 0 && !strings.HasPrefix(args[0], "-")
	case name == "python" || name == "python3":
		if startsProcesses.MatchString(command) {
			return false
		}
		if len(args) == 0 || args[0] == "-" {
			return true
		}
		// A script of its own is fine unless it may be handed the text:
		// what it does with its stdin is not known.
		return strings.HasSuffix(args[0], ".py") && !strings.HasPrefix(args[0], "-") &&
			!scriptOnHeredocLine.MatchString(command) && !scriptInPipeOrGroup.MatchString(stripped)
	case textSubcommands[name] != nil:
		if len(args) == 0 || !slices.Contains(textSubcommands[name], args[0]) {
			return false
		}
		if name == "git" {
			return !gitConfigFiles.MatchString(stripped) && !slices.Contains(args, "--ext-diff")
		}
		if (name == "cargo" || args[0] == "test") && startsProcesses.MatchString(command) {
			return false // the text may be the test that is about to run
		}
		return !slices.ContainsFunc(args[1:], func(a string) bool { return strings.HasPrefix(a, "-") && !buildFlags.MatchString(a) })
	default:
		return textCommands[name]
	}
}
