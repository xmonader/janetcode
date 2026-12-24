package shell

import (
	"slices"
	"strings"
)

// HookSkip says how a command line runs git with its hooks switched off,
// "" when it does not: --no-verify (or -n on git commit and am), core.hooksPath
// given to git or written to its config, and the variables that turn a
// hook runner off. It reads words the way the shell passes them, so a
// flag inside a commit message or another quoted string is not one.
//
// What only exists at run time goes unseen: a flag held in a variable, an
// alias already in the config, a script that runs git.
func HookSkip(line string) string {
	return hookSkip(line, nil, 0)
}

// hookRunning are the git commands that run the repository's hooks.
var hookRunning = map[string]bool{
	"commit": true, "push": true, "merge": true, "pull": true, "am": true,
	"rebase": true, "cherry-pick": true, "revert": true,
}

// verifyOptions is how a command that takes --no-verify reads its other
// options, so that the value of one is not taken for a flag: the short
// letters whose value is the rest of the word or else the next one, those
// whose value is only ever attached, and the long names that take the
// next word.
type verifyOptions struct {
	takes, attached string
	long            []string
}

var noVerifyCommands = map[string]verifyOptions{
	"commit": {takes: "mFCct", attached: "uS", long: []string{"--message", "--file", "--author", "--date", "--template", "--reuse-message", "--reedit-message", "--fixup", "--squash", "--cleanup", "--trailer", "--pathspec-from-file"}},
	"push":   {takes: "o", long: []string{"--push-option", "--repo", "--receive-pack", "--exec"}},
	"merge":  {takes: "mFsX", attached: "S", long: []string{"--message", "--file", "--strategy", "--strategy-option", "--into-name", "--cleanup"}},
	"pull":   {takes: "sX", attached: "S", long: []string{"--strategy", "--strategy-option"}},
	"am":     {takes: "Cp", attached: "S"},
	"rebase": {takes: "sXxC", attached: "S", long: []string{"--onto", "--strategy", "--strategy-option", "--exec"}},
}

func hookSkip(line string, env []string, depth int) string {
	if depth > MaxWrapperDepth {
		return ""
	}
	if !HeredocRunsCode(line) {
		line = StripHeredocs(line)
	}
	line = ifsRe.ReplaceAllString(line, " ")
	// What the line exports, or sets for itself, holds for the commands
	// after it.
	env = slices.Clip(env)
	inCase := false
	for _, seg := range Segments(line) {
		toks, _ := commandArgs(seg)
		if set, ok := exported(toks); ok {
			env = append(env, set...)
			continue
		}
		if why := hookSkipWords(toks, env, depth); why != "" {
			return why
		}
		var arm []string
		if arm, inCase = caseArm(toks, inCase); len(arm) > 0 {
			if why := hookSkipWords(arm, env, depth); why != "" {
				return why
			}
		}
	}
	for _, body := range substitutions(line) {
		if why := hookSkip(body, env, depth+1); why != "" {
			return why
		}
	}
	return ""
}

// exported returns the assignments of a segment that is nothing but
// assignments, or an export of them.
func exported(toks []string) ([]string, bool) {
	if len(toks) > 0 && (toks[0] == "export" || toks[0] == "declare" || toks[0] == "typeset") {
		var out []string
		for _, t := range toks[1:] {
			if assignmentRe.MatchString(t) {
				out = append(out, t)
			}
		}
		return out, true
	}
	for _, t := range toks {
		if !assignmentRe.MatchString(t) {
			return nil, false
		}
	}
	return toks, len(toks) > 0
}

// hookSkipWords is HookSkip for one command's words, looking through what
// only runs another command.
func hookSkipWords(toks, env []string, depth int) string {
	if depth > MaxWrapperDepth {
		return ""
	}
	env = slices.Clip(env)
	for len(toks) > 0 && (assignmentRe.MatchString(toks[0]) || leadingKeywords[toks[0]]) {
		if assignmentRe.MatchString(toks[0]) {
			env = append(env, toks[0])
		}
		toks = toks[1:]
	}
	toks = commandWords(toks)
	if len(toks) == 0 {
		return ""
	}
	switch toks[0] {
	case "sudo", "doas", "nice", "nohup", "time", "command", "exec", "builtin", "stdbuf", "unbuffer", "timeout", "xargs",
		"setsid", "ionice", "taskset", "chrt", "busybox":
		return hookSkipWords(wrapped(toks), env, depth+1)
	case "env":
		inner, _, _ := envWrapped(toks)
		for _, t := range toks[1 : len(toks)-len(inner)] {
			if assignmentRe.MatchString(t) {
				env = append(env, t)
			}
		}
		return hookSkipWords(inner, env, depth+1)
	case "sh", "bash", "zsh", "dash", "ksh":
		if line, ok := shellCommand(toks); ok {
			return hookSkip(line, env, depth+1)
		}
	case "eval":
		return hookSkip(strings.Join(toks[1:], " "), env, depth+1)
	case "find":
		_, _, _, execs := findCommand(toks)
		for _, ex := range execs {
			if why := hookSkipWords(ex, env, depth+1); why != "" {
				return why
			}
		}
	case "git":
		return gitHookSkip(toks[1:], env, depth)
	}
	return ""
}

// gitHookSkip reads the words after "git".
func gitHookSkip(args, env []string, depth int) string {
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		name, value, joined := strings.Cut(args[i], "=")
		switch name {
		case "-c", "--config-env":
			if !joined || name == "-c" {
				if i++; i >= len(args) {
					return ""
				}
				value = args[i]
			}
			if key, _, _ := strings.Cut(value, "="); strings.EqualFold(key, "core.hooksPath") {
				return name + " core.hooksPath"
			}
		case "-C", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--attr-source":
			if !joined {
				i++
			}
		}
	}
	if i >= len(args) {
		return ""
	}
	sub, rest := args[i], args[i+1:]
	switch sub {
	case "config":
		return configHookSkip(rest)
	case "submodule":
		if k := slices.Index(rest, "foreach"); k >= 0 {
			return hookSkip(strings.Join(rest[k+1:], " "), env, depth+1)
		}
	}
	if !hookRunning[sub] {
		return ""
	}
	for _, a := range env {
		if hooksOffBy(a) {
			return a
		}
	}
	opts, ok := noVerifyCommands[sub]
	if !ok {
		return ""
	}
	for j := 0; j < len(rest); j++ {
		a := rest[j]
		switch {
		case a == "--":
			return ""
		case strings.HasPrefix(a, "--"):
			name, value, joined := strings.Cut(a, "=")
			// git takes the start of a long option for the whole of it.
			// Where the start is too short to be told from --no-verbose
			// git refuses it, and asking about that costs nothing.
			if len(name) >= len("--no-v") && strings.HasPrefix("--no-verify", name) {
				return "git " + sub + " " + name
			}
			if !joined && slices.Contains(opts.long, name) {
				if j++; j < len(rest) {
					value = rest[j]
				}
			}
			if sub == "rebase" && name == "--exec" {
				if why := hookSkip(value, env, depth+1); why != "" {
					return why
				}
			}
		case len(a) > 1 && a[0] == '-':
			for k := 1; k < len(a); k++ {
				// -n is --no-verify to commit and am; to push it is a
				// dry run and to merge it is --no-stat.
				if a[k] == 'n' && (sub == "commit" || sub == "am") {
					return "git " + sub + " -n"
				}
				if strings.IndexByte(opts.attached, a[k]) >= 0 {
					break
				}
				if strings.IndexByte(opts.takes, a[k]) >= 0 {
					value := a[k+1:]
					if value == "" {
						if j++; j < len(rest) {
							value = rest[j]
						}
					}
					if sub == "rebase" && a[k] == 'x' {
						if why := hookSkip(value, env, depth+1); why != "" {
							return why
						}
					}
					break
				}
			}
		}
	}
	return ""
}

// configHookSkip reports a git config call that sets core.hooksPath: the
// key with a value after it.
func configHookSkip(args []string) string {
	var words []string
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "--get"), strings.HasPrefix(a, "--unset"), a == "--list", a == "-l":
			return ""
		case !strings.HasPrefix(a, "-"):
			words = append(words, a)
		}
	}
	if len(words) > 0 && (words[0] == "get" || words[0] == "unset") {
		return ""
	}
	for i, w := range words {
		if strings.EqualFold(w, "core.hooksPath") && i+1 < len(words) {
			return "git config core.hooksPath"
		}
	}
	return ""
}

// hooksOffBy reports an assignment that turns hooks off for the git
// command it reaches: a hook runner's own switch, or config handed to git
// through the environment that can move core.hooksPath.
func hooksOffBy(assignment string) bool {
	name, value, _ := strings.Cut(assignment, "=")
	off := value == "0" || strings.EqualFold(value, "false")
	switch {
	case name == "HUSKY", name == "LEFTHOOK":
		return off
	case name == "HUSKY_SKIP_HOOKS":
		return value != "" && !off
	case name == "SKIP", name == "LEFTHOOK_EXCLUDE":
		return value != ""
	case name == "GIT_CONFIG_GLOBAL", name == "GIT_CONFIG_SYSTEM":
		return true
	case name == "GIT_CONFIG_PARAMETERS", strings.HasPrefix(name, "GIT_CONFIG_KEY_"):
		return strings.Contains(strings.ToLower(value), "core.hookspath")
	}
	return false
}
