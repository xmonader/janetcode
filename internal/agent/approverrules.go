package agent

import (
	"regexp"
	"slices"
	"strings"
)

// The per-program half of approverGate (approvergate.go): for programs the
// model may be asked about, the arguments that turn them into something
// else — a publish, a new dependency, inline code, another program.

// programRule is why name with args must go to the user, or "". piped is
// whether it reads another command's output.
func programRule(name string, args []string, piped bool) string {
	no := name + " with these arguments is for the user to approve"
	if name == "go" { // which reads --flag as -flag
		args = slices.Clone(args)
		for i, a := range args {
			if strings.HasPrefix(a, "--") && len(a) > 2 {
				args[i] = a[1:]
			}
		}
	}
	// Flags that hand another program to the one being run.
	for _, a := range args {
		if a == "-exec" || strings.HasPrefix(a, "-exec=") || strings.HasPrefix(a, "--exec") || strings.Contains(a, "toolexec") ||
			strings.HasPrefix(a, "-vettool") || strings.HasPrefix(a, "--checkpoint-action") || strings.HasPrefix(a, "--to-command") ||
			strings.HasPrefix(a, "--use-compress-program") || strings.HasPrefix(a, "--compress-prog") || strings.HasPrefix(a, "--filter=sh") || strings.HasPrefix(a, "--unzip-command") || a == "-TT" || name == "tar" && strings.HasPrefix(a, "-I") ||
			strings.Contains(a, "extld") || strings.HasPrefix(a, "--pre=") || a == "--pre" {
			return no
		}
	}
	has := func(words ...string) bool {
		return slices.ContainsFunc(args, func(a string) bool {
			flag, _, _ := strings.Cut(a, "=")
			return slices.Contains(words, flag)
		})
	}
	sub, rest := firstArg(args)
	if taskRunners[name] && slices.ContainsFunc(args, func(a string) bool { return releases.MatchString(a) }) {
		return no
	}
	switch base := versionTail.ReplaceAllString(name, ""); {
	case name == "git":
		return gitRule(args)
	case base == "python" || base == "pypy":
		return interpreterRule(no, args, piped, "-u", "-B")
	case base == "node" || base == "nodejs" || base == "perl" || base == "ruby" || base == "php" || base == "lua" || base == "tclsh" || base == "rscript" || base == "julia":
		return interpreterRule(no, args, piped, "--test")
	case name == "deno":
		if piped || !slices.Contains([]string{"test", "fmt", "lint", "check"}, sub) {
			return no
		}
	case name == "npm" || name == "pnpm" || name == "yarn" || name == "bun":
		for _, a := range args {
			if a == "--" {
				break
			}
			// npm takes any setting as a flag, and one cut short: only
			// these are known to change nothing about what runs.
			if strings.HasPrefix(a, "-") && !npmFlags[a] {
				return no
			}
		}
		if p, _ := firstArg(rest); name == "bun" && strings.HasPrefix(sub, "run") && strings.ContainsAny(p, "./") {
			return no
		}
		switch sub {
		case "test", "t", "run", "run-script", "start", "build", "lint", "fmt", "format", "typecheck", "ls", "list", "outdated", "why":
		case "install", "i", "ci", "":
			// Restoring what the project already declares, never adding.
			if p, _ := firstArg(rest); p != "" || piped || sub == "" && name != "yarn" {
				return no
			}
		default:
			return no
		}
	case name == "go":
		if has("-overlay", "-modfile", "-C", "-coverprofile", "-cpuprofile", "-memprofile", "-blockprofile", "-mutexprofile", "-trace", "-outputdir", "-test.coverprofile") || slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "@") }) {
			return no
		}
		switch sub {
		case "build", "test", "vet", "fmt", "list", "doc", "version", "run", "clean":
			if sub == "clean" && has("-modcache", "-cache") {
				return no
			}
		case "mod":
			if p, _ := firstArg(rest); !slices.Contains([]string{"download", "tidy", "verify", "why", "graph"}, p) {
				return no
			}
		case "env":
			if has("-w", "-u") {
				return no
			}
		default:
			return no
		}
	case name == "cargo":
		if has("--config", "-Z", "--manifest-path", "--target-dir") ||
			!slices.Contains([]string{"build", "check", "test", "fmt", "clippy", "run", "doc", "bench", "clean", "tree", "metadata", "fetch"}, sub) {
			return no
		}
	case name == "uv" || name == "poetry":
		if !slices.Contains([]string{"run", "sync", "build", "lock", "install"}, sub) || piped {
			return no
		}
		if p, _ := firstArg(rest); sub == "run" && (p == "" || !strings.HasSuffix(p, ".py") && !mayAsk(p) || versionTail.ReplaceAllString(programName(p), "") == "python") {
			return no
		}
	case name == "composer" || name == "bundle" || name == "mix":
		if !slices.Contains([]string{"install", "test", "compile", "format", "validate", "exec"}, sub) || sub == "exec" {
			return no
		}
	case name == "make" || name == "gmake" || name == "just":
		if piped || slices.ContainsFunc(args, func(a string) bool {
			return strings.Contains(a, "=") || strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-C") || strings.HasPrefix(a, "-I") ||
				strings.HasPrefix(a, "-E") || strings.HasPrefix(a, "--file") || strings.HasPrefix(a, "--directory") || strings.HasPrefix(a, "--eval") || strings.HasPrefix(a, "--makefile")
		}) {
			return no
		}
	case name == "sort":
		// -o writes a file, and long options may be cut short.
		if slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "--") || strings.HasPrefix(a, "-") && strings.Contains(a, "o")
		}) {
			return no
		}
	case name == "uniq":
		// A second name is the file it writes.
		if _, more := firstArg(args); len(more) > 0 {
			return no
		}
	case name == "tree" || name == "xxd" && !has("-r"):
		if has("-o") || name == "xxd" && len(args) > 1 {
			return no
		}
	case name == "golangci-lint":
		if !slices.Contains([]string{"run", "fmt", "linters", "version"}, sub) || configured(args) {
			return no
		}
	case configTools[name]:
		if configured(args) {
			return no
		}
	case name == "find":
		if slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-exec") || strings.HasPrefix(a, "-ok") || a == "-delete" || strings.HasPrefix(a, "-fprint") || a == "-fls"
		}) {
			return no
		}
	case name == "sed":
		return sedRule(no, args)
	case base == "awk" || name == "gawk" || name == "mawk" || name == "nawk":
		if slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "-l") || strings.HasPrefix(a, "-E") ||
				awkRuns.MatchString(a)
		}) {
			return no
		}
	case name == "chmod":
		mode, _ := firstArg(args)
		if !slices.Contains([]string{"+x", "u+x", "a+x", "755", "644", "600", "700"}, mode) ||
			slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }) {
			return no
		}
	case name == "base64" || name == "base32" || name == "xxd" || name == "uudecode":
		if name == "uudecode" || slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "--decode") || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a, "dDr")
		}) {
			return no
		}
	}
	return ""
}

var npmFlags = wordSet("-s --silent --if-present --workspaces -ws --frozen-lockfile --immutable --production --omit=dev --ignore-scripts --prefer-offline --no-audit --no-fund --legacy-peer-deps")

// configTools load code named by a configuration or plugin flag.
var configTools = wordSet("prettier eslint jest vitest biome tsc pytest ruff black mypy flake8 isort pyright pylint rspec rubocop phpunit ctest")

// configured reports a flag that names a configuration, plugin or module.
func configured(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		for _, p := range []string{"-c", "-p", "-r", "-S", "--co", "--pl", "--ru", "--re", "--par", "--pr", "--se", "--gl", "--boot", "--load", "--build", "--script", "--test-command", "--env", "--runner", "--transform", "--rootdir", "--override"} {
			if strings.HasPrefix(a, p) && a != "--reverse" && a != "--coverage" {
				return true
			}
		}
		return false
	})
}

// taskRunners run tasks the project names.
var taskRunners = wordSet("npm pnpm yarn bun deno make gmake just mvn mvnw gradle gradlew dotnet swift composer bundle mix poetry uv")

// releases are the task names of build tools that send something out.
var releases = regexp.MustCompile(`(?i)deploy|publish|release|push|upload`)

var awkRuns = regexp.MustCompile(`system|getline|[|>@]`)

// firstArg is the first argument that is no flag, and what follows it.
func firstArg(args []string) (string, []string) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a, args[i+1:]
		}
	}
	return "", nil
}

// interpreterRule allows an interpreter only to run a script or a test
// module of the workspace: no inline code, nothing read from stdin.
func interpreterRule(no string, args []string, piped bool, flags ...string) string {
	if piped {
		return no
	}
	for i, a := range args {
		switch {
		case a == "-m":
			if i+1 < len(args) && slices.Contains([]string{"pytest", "unittest", "compileall", "black", "ruff", "mypy", "flake8", "isort"}, args[i+1]) {
				return ""
			}
			return no
		case a == "--version" || a == "--test":
			if slices.Contains(flags, a) || a == "--version" {
				return ""
			}
			return no
		case slices.Contains(flags, a):
		case strings.HasPrefix(a, "-"):
			return no
		default:
			return ""
		}
	}
	return no
}

// sedScript is the whole of a sed script that only prints, deletes or
// substitutes; w, r and e commands and flags read, write and run.
var sedScript = regexp.MustCompile(`^(([0-9]+|\$)(,([0-9]+|\$))?|/[^/;]*/)?([pd]|s/[^/;]*/[^/;]*/[gip0-9]*)$`)

func sedRule(no string, args []string) string {
	scripted := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-n" || a == "-E" || a == "-r" || a == "-i" || a == "-i.bak":
		case a == "-e" && i+1 < len(args):
			i++
			if !plainSed(args[i]) {
				return no
			}
			scripted = true
		case strings.HasPrefix(a, "-"):
			return no
		case !scripted:
			if !plainSed(a) {
				return no
			}
			scripted = true
		}
	}
	return ""
}

func plainSed(script string) bool {
	for _, part := range strings.Split(script, ";") {
		if !sedScript.MatchString(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

// gitRule allows the subcommands that stay in this repository and lose
// nothing already committed.
func gitRule(args []string) string {
	const no = "this git command is for the user to approve"
	if len(args) > 0 && args[0] == "--no-pager" {
		args = args[1:]
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return no
	}
	sub, rest := args[0], args[1:]
	for _, a := range rest {
		if a == "--" {
			break
		}
		// git takes a long option cut short, so these are matched by
		// their beginnings.
		if strings.HasPrefix(a, "--ou") || strings.HasPrefix(a, "--ext") || strings.HasPrefix(a, "--textc") || strings.HasPrefix(a, "--open") || strings.HasPrefix(a, "--for") ||
			sub == "add" && strings.HasPrefix(a, "--f") {
			return no
		}
	}
	// short reports a short-option cluster holding one of letters; a
	// message glued to -m is not one.
	short := func(letters string) bool {
		return slices.ContainsFunc(rest, func(a string) bool {
			if len(a) < 2 || a[0] != '-' || a[1] == '-' {
				return false
			}
			flags, _, _ := strings.Cut(a[1:], "m")
			return strings.ContainsAny(flags, letters)
		})
	}
	only := func(flags ...string) bool {
		return !slices.ContainsFunc(rest, func(a string) bool { return strings.HasPrefix(a, "-") && !slices.Contains(flags, a) })
	}
	switch sub {
	case "status", "diff", "log", "show", "blame", "ls-files", "rev-parse", "describe", "shortlog", "cat-file":
	case "mv":
		if short("f") || slices.ContainsFunc(rest, func(a string) bool { return strings.HasPrefix(a, "--f") }) {
			return no
		}
	case "grep":
		if short("O") {
			return no
		}
	case "add":
		if short("f") {
			return no
		}
	case "commit":
		if short("n") || slices.ContainsFunc(rest, func(a string) bool {
			return strings.HasPrefix(a, "--am") || strings.HasPrefix(a, "--no-v") || strings.HasPrefix(a, "--fix") || strings.HasPrefix(a, "--sq")
		}) {
			return no
		}
	case "branch":
		if !only("-a", "-r", "-v", "-vv", "--list", "--show-current") {
			return no
		}
	case "checkout":
		// Only a new branch: any other form can overwrite files.
		if len(rest) < 2 || len(rest) > 3 || rest[0] != "-b" || !only("-b") {
			return no
		}
	case "switch":
		if !only("-c") {
			return no
		}
	case "stash":
		if len(rest) > 0 && rest[0] != "push" && rest[0] != "list" && rest[0] != "show" {
			return no
		}
	default:
		return no
	}
	return ""
}
