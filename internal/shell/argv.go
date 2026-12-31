package shell

import (
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Commands returns every command a line runs, one per entry, as the
// shell would split it: the segments of the line (pipes, &&, ||, ;, &,
// newlines) and, recursively, the segments of every command and process
// substitution it holds. A here-document's body is stdin, not commands,
// so it is taken out first (see StripHeredocs) — unless the command it
// feeds is itself an interpreter (see HeredocRunsCode), in which case
// every line of it is a command and is returned as one.
func Commands(line string) []string {
	var out []string
	for _, outer := range outerLines(line) {
		for _, seg := range Segments(outer) {
			if seg = strings.TrimSpace(seg); seg != "" {
				out = append(out, seg)
			}
		}
	}
	return out
}

// outerLines is the line and, recursively, every line it substitutes, each
// with its own substitutions taken out.
func outerLines(line string) []string {
	var out []string
	var walk func(s string, depth int)
	walk = func(s string, depth int) {
		if depth > MaxWrapperDepth {
			return
		}
		if !HeredocRunsCode(s) {
			s = StripHeredocs(s)
		}
		outer, bodies := SplitSubstitutions(s)
		out = append(out, outer)
		for _, b := range bodies {
			walk(b, depth+1)
		}
	}
	walk(line, 0)
	return out
}

// interpreters read the program they run from stdin when given no
// script, so a here-document fed to one is code rather than data. ssh
// runs its stdin on the remote host.
var interpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "fish": true, "mksh": true,
	"python": true, "python3": true, "python2": true, "perl": true, "ruby": true, "node": true, "php": true,
	"lua": true, "tclsh": true, "ssh": true, "eval": true, "source": true, ".": true, "osascript": true, "pwsh": true,
}

// HeredocRunsCode reports whether a here-document on the line feeds a
// command that runs what it reads — `bash <<EOF`, `ssh host <<EOF`,
// `python3 - <<EOF` — so that its body has to be judged as commands.
func HeredocRunsCode(line string) bool {
	if !strings.Contains(line, "<<") {
		return false
	}
	lines := []string{line}
	for i := 0; i < len(lines) && i < 64; i++ {
		outer, bodies := SplitSubstitutions(lines[i])
		lines = append(lines, bodies...)
		for _, seg := range Segments(outer) {
			if !strings.Contains(seg, "<<") {
				continue
			}
			if toks := ArgvOf(seg); len(toks) > 0 && interpreters[path.Base(toks[0])] {
				return true
			}
		}
	}
	return false
}

// ArgvOf is one command's words the way the command sees them: quotes
// removed, leading VAR=value assignments dropped, a path to the program
// reduced to its name (/usr/bin/rm is rm), and wrappers that only run
// another command (sudo, env, nice, timeout, xargs, nohup, command,
// exec, time, stdbuf, doas) looked through, so `sudo -u root rm -rf x`
// is rm. `sh -c '…'` is not unwrapped here — its argument is a command
// line of its own; Argvs follows it.
func ArgvOf(seg string) []string {
	toks, _ := commandArgs(strings.TrimSpace(seg))
	return unwrapped(toks)
}

// maxWrappers bounds how many wrappers around one command are looked through.
// Each takes words away, so it is only reached on purpose.
const maxWrappers = 64

// unwrapped is ArgvOf for a command already split into words.
func unwrapped(toks []string) []string {
	for range maxWrappers {
		toks = commandWords(toks)
		if len(toks) == 0 {
			return nil
		}
		switch toks[0] {
		case "sudo", "doas", "nice", "timeout", "xargs", "time", "stdbuf", "exec", "setsid", "ionice", "taskset", "chrt", "busybox":
			toks = wrapped(toks)
		case "nohup":
			toks = wrapped(toks)
		case "command", "builtin":
			if toks = toks[1:]; len(toks) > 1 && (toks[0] == "-p" || toks[0] == "--") {
				toks = toks[1:]
			}
		case "env":
			toks, _, _ = envWrapped(toks)
		default:
			return toks
		}
	}
	return toks
}

// InnerCommands returns the commands of a line that stand behind the words
// of a compound command: touch f in `{ touch f; }`, in `if x; then touch f;
// fi` and in `case x in x) touch f;; esac`. Segments keeps those words, and
// a rule naming the command would not match there. The words come back
// joined by single spaces, their quotes removed.
func InnerCommands(line string) []string {
	var out []string
	for _, argv := range innerArgvs(line) {
		out = append(out, strings.Join(argv, " "))
	}
	return out
}

// innerArgvs is InnerCommands with each command's words kept apart.
func innerArgvs(line string) [][]string {
	var out [][]string
	inCase := false
	for _, seg := range Segments(line) {
		toks := Words(seg)
		inner, opened := behindKeywords(toks)
		if len(inner) < len(toks) {
			out = append(out, inner)
		}
		if opened {
			inCase = true
			continue
		}
		var arm []string
		if arm, inCase = caseArm(toks, inCase); len(arm) > 0 {
			inner, _ = behindKeywords(arm)
			out = append(out, arm, inner)
		}
	}
	return out
}

// behindKeywords drops the words of compound commands from the front of
// a segment's words, up to a command or a case that has no arm yet.
// inCase is whether a case was among them.
func behindKeywords(w []string) (rest []string, inCase bool) {
	for len(w) > 0 {
		switch first := w[0]; {
		case leadingKeywords[first], first == "}", first == "esac" && len(w) > 1:
			w = w[1:]
		case first == "time":
			w = wrapped(w)
		case first == "coproc":
			if w = w[1:]; len(w) > 1 && (leadingKeywords[w[1]] || w[1] == "case") {
				w = w[1:] // its name
			}
		case first == "function" && len(w) > 2:
			w = w[2:]
		case first == "[[":
			end := slices.Index(w, "]]")
			if end < 0 || end+1 == len(w) || !leadingKeywords[w[end+1]] {
				return w, inCase
			}
			w = w[end+1:]
		case first == "case":
			inCase = true
			k := slices.Index(w, "in")
			if k < 0 || k+2 >= len(w) {
				return w, inCase
			}
			w = w[k+2:]
		default:
			return w, inCase
		}
	}
	return w, inCase
}

// RawArgv is one command's words with quotes removed and nothing else
// changed: what an allow rule is matched against, since an allow must
// not see through a wrapper (sudo go test is not go test).
func RawArgv(seg string) []string { return Words(strings.TrimSpace(seg)) }

// Argvs is every command a line runs as its argv (see ArgvOf), with the
// command line inside a `sh -c` followed as well.
func Argvs(line string) [][]string {
	var out [][]string
	var walk func(l string, depth int)
	walk = func(l string, depth int) {
		if depth > MaxWrapperDepth {
			return
		}
		for _, seg := range Commands(l) {
			argv := ArgvOf(seg)
			if len(argv) == 0 {
				continue
			}
			out = append(out, argv)
			if inner, ok := shellCommand(argv); ok && interpreters[argv[0]] {
				walk(inner, depth+1)
			}
		}
	}
	walk(line, 0)
	return out
}

// EveryArgv is every command a line would run, as far as the line shows it:
// Argvs, and also the arms of a case, and what eval, trap, watch, su -c,
// flock, chroot, a tracer and find -exec run. It is for rules that deny or
// ask, where one command too many costs a question and one too few lets a
// denied command through. A command with redirections is there twice, with
// and without them; so is git with options before its subcommand. all is
// false when the line nests so deeply that not every command was followed.
func EveryArgv(line string) (out [][]string, all bool) {
	all = true
	tooFar := func(depth int) bool {
		if depth > maxEveryDepth || len(out) > maxEveryArgv {
			all = false
		}
		return !all
	}
	var walk func(line string, depth int)
	var add func(words []string, depth int)
	add = func(words []string, depth int) {
		if len(words) == 0 || tooFar(depth) {
			return
		}
		// Quoted or not is no longer known here, so a word such as '>x' may be
		// an argument or a redirection: both readings are followed.
		readings := [][]string{words}
		if plain := withoutRedirects(words); !slices.Equal(plain, words) {
			readings = append(readings, plain)
		}
		for _, words := range readings {
			argv := unwrapped(words)
			if len(argv) == 0 {
				continue
			}
			out = append(out, argv)
			lines, inner := runsInTurn(argv)
			for _, l := range lines {
				walk(l, depth+1)
			}
			for _, w := range inner {
				add(w, depth+1)
			}
		}
	}
	walk = func(line string, depth int) {
		if tooFar(depth) {
			return
		}
		for _, outer := range outerLines(line) {
			for _, seg := range Segments(outer) {
				words, _ := commandArgs(strings.TrimSpace(seg))
				add(words, depth)
			}
			for _, words := range innerArgvs(outer) {
				add(words, depth)
			}
		}
	}
	walk(line, 0)
	return out, all
}

const (
	maxEveryDepth = 16
	maxEveryArgv  = 4096
)

// runnerArgFlags are, per command that runs another, the short options that
// take an argument.
var runnerArgFlags = map[string]string{
	"script": "EIOBTmo", "unshare": "RwSG", "strace": "oepsuEPaSbXI", "ltrace": "oepsunaDAlwF", "unbuffer": "", "chroot": "", "flock": "wE", "runuser": "ugGs", "su": "gGsw", "watch": "nq",
}

// runnerLongFlags are the long options that take the next word.
var runnerLongFlags = []string{"--interval", "--equexit", "--timeout", "--wait", "--conflict-exit-code", "--user", "--group", "--supp-group", "--shell",
	"--output", "--expr", "--trace", "--root", "--wd", "--log-out", "--log-in", "--log-io", "--log-timing", "--logging-format", "--echo", "--output-limit"}

// runsInTurn is what a command runs itself: command lines, and commands
// already split into words.
func runsInTurn(argv []string) (lines []string, commands [][]string) {
	name, args := path.Base(argv[0]), argv[1:]
	// operands skips the options at the front.
	operands := func() []string {
		i := 0
		for ; i < len(args) && len(args[i]) > 1 && args[i][0] == '-'; i++ {
			if args[i] == "--" {
				return args[i+1:]
			}
			if flagTakesNext(args[i], runnerArgFlags[name]) || slices.Contains(runnerLongFlags, args[i]) {
				i++
			}
		}
		return args[min(i, len(args)):]
	}
	switch name {
	case "eval":
		lines = append(lines, strings.Join(args, " "))
	case "trap":
		if rest := operands(); len(rest) > 1 {
			lines = append(lines, rest[0])
		}
	case "watch":
		lines = append(lines, strings.Join(operands(), " "))
	case "su", "runuser", "script":
		for i, a := range args {
			if (a == "--command" || a == "--session-command") && i+1 < len(args) {
				lines = append(lines, args[i+1])
			} else if _, line, ok := strings.Cut(a, "command="); ok && strings.HasPrefix(a, "--") {
				lines = append(lines, line)
			} else if k := strings.IndexByte(a, 'c'); k > 0 && a[0] == '-' && a[1] != '-' && !strings.ContainsAny(a[1:k], runnerArgFlags[name]) {
				if k+1 < len(a) { // -c'rm x', -lc 'rm x'
					lines = append(lines, a[k+1:])
				} else if i+1 < len(args) {
					lines = append(lines, args[i+1])
				}
			}
		}
		if name == "runuser" {
			commands = append(commands, operands())
		}
	case "flock":
		if rest := operands(); len(rest) > 2 && (rest[1] == "-c" || rest[1] == "--command") {
			lines = append(lines, rest[2])
		} else if len(rest) > 1 {
			commands = append(commands, rest[1:])
		}
	case "chroot":
		if rest := operands(); len(rest) > 1 {
			commands = append(commands, rest[1:])
		}
	case "strace", "ltrace", "unbuffer", "unshare":
		commands = append(commands, operands())
	case "parallel":
		rest := operands()
		if end := slices.IndexFunc(rest, func(w string) bool { return strings.HasPrefix(w, ":::") }); end >= 0 {
			rest = rest[:end]
		}
		lines = append(lines, strings.Join(rest, " "))
	case "find":
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-exec", "-execdir", "-ok", "-okdir":
				end := i + 1
				for end < len(args) && args[end] != ";" && args[end] != "+" {
					end++
				}
				commands = append(commands, args[i+1:end])
				i = end
			}
		}
	case "git":
		i := 0
		for i < len(args) && strings.HasPrefix(args[i], "-") {
			switch args[i] {
			case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--super-prefix", "--config-env":
				i++
			}
			i++
		}
		if i > 0 && i < len(args) {
			commands = append(commands, append([]string{"git"}, args[i:]...))
		}
	default:
		if inner, ok := shellCommand(argv); ok && interpreters[name] {
			lines = append(lines, inner)
		}
	}
	return lines, commands
}

// flagTakesNext reports whether a cluster of short options ends in one, of
// those in takes, whose argument is the next word: -n 1 and -tn 1, not -n1.
func flagTakesNext(word, takes string) bool {
	if strings.HasPrefix(word, "--") {
		return false
	}
	i := strings.IndexAny(word[1:], takes)
	return i >= 0 && i+2 == len(word)
}

// schemeURL is a URL written with a scheme a network tool understands.
var schemeURL = regexp.MustCompile(`(?i)\b(?:https?|ftp|ftps|git|ssh|wss?|rsync|sftp|scp)://[^\s'"<>|;&)]+`)

// scpLike is user@host:path, the address form of scp, rsync and git.
var scpLike = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?([A-Za-z0-9.-]+\.[A-Za-z]{2,}|[A-Za-z0-9.-]+@?):`)

// netCommands take a host as an argument, and say where: "url" commands
// (curl, wget) take any number of addresses, each of which may be a bare
// host; "first" commands (ssh, nc, ping) take the host as their first
// argument and something else after it; "copy" commands (scp, rsync)
// name a remote only as host:path, every other word being a local file.
var netCommands = map[string]string{
	"curl": "url", "wget": "url", "http": "url", "https": "url", "xh": "url", "aria2c": "url",
	"ssh": "first", "sftp": "first", "nc": "first", "ncat": "first", "netcat": "first", "telnet": "first",
	"ping": "first", "ping6": "first", "dig": "first", "nslookup": "first", "host": "first", "ftp": "first", "mosh": "first",
	"scp": "copy", "rsync": "copy",
}

// hostFlags take the next word as something other than a host.
var hostArgFlags = map[string]bool{
	"-o": true, "-O": true, "-H": true, "-d": true, "--data": true, "-X": true, "-p": true, "-P": true, "-i": true, "-l": true,
	"-u": true, "-e": true, "-F": true, "-A": true, "-b": true, "-c": true, "-w": true, "-T": true, "-m": true, "-r": true,
	"--header": true, "--output": true, "--user-agent": true, "--cookie": true, "--form": true, "-L": false,
}

// NetworkHosts returns the hosts a command line would contact, as far as
// they can be told from the words: every URL with a scheme anywhere on
// the line, the host of a git remote given as an address (git clone
// git@github.com:x/y), and the host argument of ssh, scp, rsync, curl,
// wget, nc and the like. Lower-cased, port removed, in first-seen order.
// A command that reaches the network through a name it does not show
// (git push to a configured remote) has no host here.
func NetworkHosts(line string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(h string) {
		h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
		if hh, _, err := net.SplitHostPort(h); err == nil {
			h = strings.Trim(hh, "[]")
		}
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		out = append(out, h)
	}
	for _, m := range schemeURL.FindAllString(line, -1) {
		if u, err := url.Parse(m); err == nil {
			add(u.Hostname())
		}
	}
	for _, argv := range Argvs(line) {
		name := path.Base(argv[0])
		switch {
		case name == "git":
			for _, a := range argv[1:] {
				if m := scpLike.FindStringSubmatch(a); m != nil && !strings.Contains(a, "://") {
					add(strings.TrimSuffix(m[1], "@"))
				}
			}
		case netCommands[name] != "":
			kind := netCommands[name]
			for i := 1; i < len(argv); i++ {
				a := argv[i]
				if strings.HasPrefix(a, "-") {
					if hostArgFlags[a] {
						i++
					}
					continue
				}
				if strings.Contains(a, "://") {
					continue // counted above
				}
				switch kind {
				case "copy":
					if m := scpLike.FindStringSubmatch(a); m != nil && strings.Contains(a, ":") {
						add(strings.TrimSuffix(m[1], "@"))
					}
					continue
				case "first":
					a = strings.TrimPrefix(a, "@") // dig @server
				}
				if m := scpLike.FindStringSubmatch(a); m != nil {
					add(strings.TrimSuffix(m[1], "@"))
				} else if u, h, ok := strings.Cut(a, "@"); ok && u != "" && looksLikeHost(h) {
					add(h)
				} else if looksLikeHost(a) {
					add(a)
				}
				if kind == "first" {
					break
				}
			}
		}
	}
	return out
}

// looksLikeHost is a word shaped like a host name or an address: a dotted
// name with a letter-only last label, localhost, or an IP.
func looksLikeHost(w string) bool {
	if w == "localhost" {
		return true
	}
	h := w
	if hh, _, err := net.SplitHostPort(w); err == nil {
		h = hh
	} else if i := strings.IndexByte(w, '/'); i > 0 {
		h = w[:i]
	}
	if net.ParseIP(strings.Trim(h, "[]")) != nil {
		return true
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	last := labels[len(labels)-1]
	if len(last) < 2 {
		return false
	}
	for _, r := range last {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	for _, l := range labels {
		if l == "" {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// PathWords returns the words of a command line that name files: every
// argument of every command that looks like a path (it holds a / or a
// dot-name such as .env, or names an existing-looking file with an
// extension), plus redirect targets. It is broad on purpose — it feeds
// the "touches" permission scope, which a deny rule uses to keep a file
// away from every tool, and there a false positive asks where a false
// negative would leak.
func PathWords(line string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.Trim(p, `"'`)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, seg := range Commands(line) {
		for _, t := range redirectTargets(seg) {
			add(t)
		}
		argv := RawArgv(seg)
		for i, a := range argv {
			if i == 0 && !strings.Contains(a, "/") {
				continue
			}
			if strings.HasPrefix(a, "-") {
				// --file=.env
				if _, v, ok := strings.Cut(a, "="); ok {
					a = v
				} else {
					continue
				}
			}
			// curl -d @file, gcc @args: the word after @ is a file.
			a = strings.TrimPrefix(strings.TrimLeft(a, "<>"), "@")
			if strings.ContainsAny(a, "/.~") && !strings.Contains(a, "://") {
				add(a)
			}
		}
	}
	return out
}
