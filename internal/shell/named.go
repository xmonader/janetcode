package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Named is what a command line's words mean as files, for the deny and ask
// rules about paths. PathWords gives the words as they are written, and a
// rule for .env was walked past by `cat .en*`, `cd secrets && cat key` and
// `f=.env; cat $f`, none of which spells the file it reads.
type Named struct {
	// Paths are the files named, absolute: patterns expanded against the
	// disk, relative names taken from every directory the line stands in.
	Paths []string
	// Writes are those of them that the line writes.
	Writes []string
	// Copied are those whose text goes elsewhere, whether in Writes or not.
	Copied []string
	// UnknownRead and UnknownWrite are set when a command reads or writes
	// a file whose name cannot be told before it runs.
	UnknownRead, UnknownWrite bool
}

const (
	namedEntries = 5000 // directory entries looked at for one line
	namedDirs    = 16   // directories one line may stand in
)

// NamedFiles works out the files a command line names. It errs toward
// naming too much: it serves deny and ask rules only, never an allow rule.
func NamedFiles(command, root string) Named {
	n := namer{root: root, all: command, vars: map[string]string{}, loops: map[string][]fileWord{}, seen: map[string]bool{}, wrote: map[string]bool{}}
	n.blind = strings.Contains(command, "GLOBIGNORE")
	n.indirect = indirect.MatchString(command)
	n.local = root != "" && isDir(root)
	for _, text := range readings(WindowsPaths(command)) {
		n.line(text, place{dirs: []string{root}}, 0)
	}
	return n.out
}

// place is where a command may stand. A cd adds a directory and takes none
// away: it may have failed, or have run in a subshell that is over.
type place struct {
	dirs []string
	lost bool // or somewhere that cannot be told
}

func (p place) with(dir string) place {
	if slices.Contains(p.dirs, dir) {
		return p
	}
	if len(p.dirs) >= namedDirs {
		return place{dirs: p.dirs, lost: true}
	}
	return place{dirs: append(slices.Clone(p.dirs), dir), lost: p.lost}
}

type namer struct {
	root    string
	local   bool // root is on this machine, so patterns can be expanded
	out     Named
	seen    map[string]bool
	wrote   map[string]bool
	entries int
	// all is the whole line, vars what its plain NAME=value commands set.
	all  string
	vars map[string]string
	// loops are the words of each `for NAME in ...`.
	loops map[string][]fileWord
	// blind is set when the line changes how the shell reads patterns.
	blind bool
	// indirect is set when the line can change a variable, or how one is
	// split, in a way that settings does not count.
	indirect bool
}

// indirect finds f[0]=x, 'f'=x, declare -n, ${f:=x}, IFS= and a sourced file.
var indirect = regexp.MustCompile(`\w\[[^\]]*\]\+?=|\w["'\\]\w*\+?=|\b(?:declare|typeset|local)\s+-\w*n|\$\{\w+:?=|\bIFS=|(?:^|[;&|({\n])\s*(?:source|\.)\s`)

// line reads one command line and the lines it substitutes.
func (n *namer) line(command string, at place, depth int) {
	if depth > MaxWrapperDepth {
		n.out.UnknownRead, n.out.UnknownWrite = true, true
		return
	}
	command = ifsRe.ReplaceAllString(command, " ")
	outer, last := strings.Builder{}, 0
	for _, sp := range lexLine(command).spans {
		n.line(sp.body, at, depth+1)
		outer.WriteString(command[last:sp.from])
		if c := command[sp.from]; c == '<' || c == '>' {
			outer.WriteString("_") // a pipe, whose command was just read
		} else {
			outer.WriteString("$_") // text nobody can know
		}
		last = sp.to
	}
	outer.WriteString(command[last:])
	inCase := false
	for _, seg := range Segments(outer.String()) {
		words, redirs := n.fileWords(seg, at)
		if n.assign(words) {
			continue
		}
		toks := texts(words)
		if loop := commandWords(toks); len(loop) > 2 && loop[0] == "for" && loop[2] == "in" {
			n.loops[loop[1]] = words[len(words)-len(loop)+3:]
		}
		moved := false
		for _, d := range slices.Clone(at.dirs) {
			dir, known, isCd := cdTokens(toks, d, true)
			if !isCd {
				break
			}
			// Where cd goes by itself, and what ~ means, is up to HOME.
			known = known && !n.assigned("CDPATH") && !(n.assigned("HOME") && (len(commandWords(toks)) == 1 || strings.Contains(strings.Join(toks, " "), "~")))
			if moved = true; known {
				at = at.with(dir)
			} else {
				at.lost = true
			}
		}
		for _, r := range redirs {
			n.redirect(r, at)
		}
		if moved {
			continue
		}
		n.command(words, redirs, at, depth)
		var arm []string
		if arm, inCase = caseArm(toks, inCase); len(arm) > 0 && len(arm) <= len(words) {
			n.command(words[len(words)-len(arm):], redirs, at, depth)
		}
	}
}

func (n *namer) redirect(r fileRedirect, at place) {
	reads, writes := strings.Contains(r.op, "<"), strings.Contains(r.op, ">")
	if strings.HasPrefix(r.op, "<<") || strings.HasSuffix(r.op, "&") && strings.Trim(r.to.text, "0123456789-") == "" || nullDevice(r.to.text) {
		return
	}
	n.operand(r.to, at, use{reads: reads, writes: writes})
}

// command names the files of one command, looking through what only runs
// another one.
func (n *namer) command(words []fileWord, redirs []fileRedirect, at place, depth int) {
	toks := commandWords(texts(words))
	if len(toks) == 0 || depth > MaxWrapperDepth {
		return
	}
	words = words[len(words)-len(toks):]
	inner := func(rest []string) {
		if len(rest) <= len(words) {
			n.command(words[len(words)-len(rest):], redirs, at, depth+1)
		}
	}
	name := toks[0]
	switch name {
	case "sudo", "doas", "nice", "nohup", "time", "command", "exec", "builtin", "stdbuf", "unbuffer", "timeout", "xargs",
		"setsid", "ionice", "taskset", "chrt", "busybox":
		rest := wrapped(toks)
		if name == "xargs" {
			if cmd := commandWords(rest); len(cmd) > 0 && readsFiles(cmd[0]) {
				n.out.UnknownRead = true // the names come from its input
			}
		}
		inner(rest)
		return
	case "env":
		rest, chdir, _ := envWrapped(toks)
		if chdir != "" {
			at = n.enter(chdir, at)
		}
		if len(rest) < len(toks) && slices.Equal(rest, toks[len(toks)-len(rest):]) {
			inner(rest)
		} else { // -S made words of its own
			n.line(strings.Join(rest, " "), at, depth+1)
		}
		return
	case "shopt", "setopt":
		n.blind = true
	case "tar":
		at = n.tarDirs(toks, words, at)
	case "sh", "bash", "zsh", "dash", "ksh":
		// bash -O dotglob
		n.blind = n.blind || slices.ContainsFunc(toks[1:], func(tk string) bool { return namesOption.MatchString(tk) && strings.HasSuffix(tk, "O") })
		if line, ok := shellCommand(toks); ok {
			n.line(line, at, depth+1)
			// The words after it are $1, $2 and so on, which it may read.
			for _, w := range words[slices.Index(toks, line)+1:] {
				n.operand(w, at, use{reads: true})
			}
			return
		}
		if readsProgram(toks, redirs) {
			n.out.UnknownRead, n.out.UnknownWrite = true, true
		}
	case "eval":
		n.line(strings.Join(toks[1:], " "), at, depth+1)
		return
	case "find":
		_, _, _, execs := findCommand(toks)
		for _, ex := range execs {
			if cmd := commandWords(ex); len(cmd) > 0 && readsFiles(cmd[0]) && slices.Contains(ex, "{}") {
				n.out.UnknownRead = true
			}
		}
	case "git":
		at = n.git(toks, words, at)
	}
	var targets []string
	if mutators[name] {
		targets = mutatorTargets(toks)
	}
	notFiles := map[int]bool{}
	if fileReaders[name] {
		notFiles = otherOperands(name, toks)
	}
	both := copied(name, toks, notFiles)
	u := use{reads: fileReaders[name], dirs: wholeDirs(name, toks)}
	for i, w := range words {
		if i == 0 {
			continue
		}
		v := u
		v.reads = (u.reads || both[i]) && !notFiles[i]
		v.both = both[i]
		if name == "dd" || name == "openssl" { // which say what each word is
			v.reads = strings.HasPrefix(w.text, "if=") || toks[i-1] == "-in"
		}
		v.writes = slices.Contains(targets, w.text)
		n.operand(w, at, v)
	}
}

// namesOption matches the -o of a shell, whose value is the next word.
var namesOption = regexp.MustCompile(`^[-+][A-Za-z]*[oO]$`)

// tarDirs takes in the directories that tar is told to go to.
func (n *namer) tarDirs(toks []string, words []fileWord, at place) place {
	for i, tk := range toks {
		dir, ok := strings.CutPrefix(tk, "--directory=")
		if !ok && strings.HasPrefix(tk, "-C") {
			dir, ok = tk[2:], len(tk) > 2
		}
		w := words[i]
		if i > 0 && (toks[i-1] == "--directory" || shortOptions.MatchString(toks[i-1]) && strings.HasSuffix(toks[i-1], "C")) {
			dir, ok = tk, true
		}
		switch {
		case ok && (w.opaque || w.glob):
			n.out.UnknownRead = true
		case ok:
			at = n.enter(dir, at)
		}
	}
	return at
}

// readsProgram reports a shell that takes the commands it runs from its input
// (echo ... | bash). A here-document's are read as commands of the line.
func readsProgram(toks []string, redirs []fileRedirect) bool {
	for _, r := range redirs {
		if r.op == "<<" || r.op == "<<-" {
			return false
		}
	}
	for i, tk := range toks[1:] {
		switch {
		case tk == "-s" || tk == "-":
			return true
		case tk == "--version" || tk == "--help":
			return false
		case !strings.HasPrefix(tk, "-") && !strings.HasPrefix(tk, "+") && !namesOption.MatchString(toks[i]) && toks[i] != "--rcfile" && toks[i] != "--init-file":
			return false // a script file
		}
	}
	return true
}

// wholeDirs reports whether a command reads all that is in a directory it is
// given, so that one a bare * brought in counts.
func wholeDirs(name string, toks []string) bool {
	letters := ""
	switch name {
	case "tar", "zip", "rsync", "mv", "rg", "ag", "ack":
		return true
	case "cp":
		letters = "rRa"
	case "grep", "egrep", "fgrep":
		letters = "rR"
	case "diff", "scp":
		letters = "r"
	default:
		return false
	}
	return slices.ContainsFunc(toks[1:], func(tk string) bool {
		return longOption(tk, "--recursive") || longOption(tk, "--archive") || longOption(tk, "--dereference-recursive") ||
			shortOptions.MatchString(tk) && strings.ContainsAny(tk, letters)
	})
}

// copied are the operands of a command that puts what is in one file into
// another: all but the last, which it writes, or all when an option names
// that. These are read as well as written.
func copied(name string, toks []string, notFiles map[int]bool) map[int]bool {
	out := map[int]bool{}
	switch name {
	case "cp", "mv", "ln", "install", "rsync", "scp":
	case "perl", "ruby":
		// Without -i they print what they make of the files.
		if !slices.ContainsFunc(toks[1:], inPlace.MatchString) {
			for i := 1; i < len(toks); i++ {
				out[i] = true
			}
		}
		return out
	default:
		return out
	}
	last := 0
	for i, tk := range toks {
		if i == 0 || notFiles[i] || strings.HasPrefix(tk, "-") {
			if name != "rsync" && name != "scp" && (strings.HasPrefix(tk, "--target") || shortOptions.MatchString(tk) && strings.Contains(tk, "t")) {
				last = -1
			}
			continue
		}
		out[i] = true
		if last >= 0 {
			last = i
		}
	}
	delete(out, last)
	return out
}

var inPlace = regexp.MustCompile(`^-[A-Za-z0-9]*i`)

var shortOptions = regexp.MustCompile(`^-[A-Za-z]+$`)

// valueOptions are, per command, the options whose next word is a number, a
// pattern or the like and not a file it reads: the short ones as letters,
// then the long ones. Without them `head -n $N main.go` read a file named $N.
var valueOptions = map[string][]string{
	"head": {"nc", "--lines", "--bytes"}, "tail": {"ncs", "--lines", "--bytes", "--pid", "--sleep-interval"},
	"grep": {"ABCDdm", "--after-context", "--before-context", "--context", "--max-count", "--include", "--exclude", "--exclude-dir", "--label"},
	"rg": {"ABCEgmMjrtT", "--after-context", "--before-context", "--context", "--max-count", "--glob", "--iglob", "--type", "--type-not", "--max-depth",
		"--replace", "--sort", "--sortr", "--threads", "--color", "--encoding", "--max-columns"},
	"ag": {"ABCGm", "--ignore", "--depth"}, "ack": {"ABCm", "--type"},
	"sed": {"l", "--line-length"}, "awk": {"Fv", "--field-separator", "--assign"},
	"jq": {"", "--indent", "--arg", "--argjson"}, "yq": {"oIp", "--output-format", "--indent"},
	"cut":  {"bcdf", "--bytes", "--characters", "--delimiter", "--fields", "--output-delimiter"},
	"sort": {"kStT", "--key", "--buffer-size", "--field-separator", "--parallel"}, "uniq": {"fsw", "--skip-fields", "--skip-chars", "--check-chars"},
	"nl": {"bdfhilnsvw"}, "od": {"AjNtS"}, "xxd": {"cglos"}, "hexdump": {"nse"}, "strings": {"nte"}, "fold": {"w", "--width"}, "fmt": {"wpg", "--width"},
	"base64": {"w", "--wrap"}, "base32": {"w", "--wrap"}, "paste": {"d", "--delimiters"}, "join": {"12aeotjv"}, "column": {"so"},
	"diff": {"CUWIxF", "--width", "--label", "--exclude"}, "cmp": {"in"},
	"cp": {"tS", "--target-directory", "--suffix"}, "mv": {"tS", "--target-directory", "--suffix"}, "ln": {"tS", "--target-directory", "--suffix"},
	"install": {"gmotS", "--mode", "--owner", "--group", "--target-directory"},
	"tar":     {"CIbHV", "--directory", "--exclude", "--transform", "--strip-components"}, "rsync": {"eBfM", "--rsh", "--exclude", "--include", "--bwlimit"},
	"scp": {"cFJloPSX"},
}

func init() {
	for alias, of := range map[string]string{"egrep": "grep", "fgrep": "grep", "zgrep": "grep", "gawk": "awk", "mawk": "awk"} {
		valueOptions[alias] = valueOptions[of]
	}
}

// takesProgram are the short options that give a command its program: on the
// command line (e) or in a file (f). jq and yq have another use for -e.
var takesProgram = map[string]string{
	"grep": "ef", "egrep": "ef", "fgrep": "ef", "zgrep": "ef", "rg": "ef", "sed": "ef", "awk": "ef", "gawk": "ef", "mawk": "ef", "jq": "f",
}

// otherOperands are the words of a file reader that are not files: the values
// of its options, and the program of one that takes a program. It must not
// take a file for one of those, so an option not known here has no value.
func otherOperands(name string, toks []string) map[int]bool {
	out := map[int]bool{}
	program := !scripted[name] // whether it has been given
	opts := valueOptions[name]
	if opts == nil {
		opts = []string{""}
	}
	for i := 1; i < len(toks); i++ {
		tk := toks[i]
		switch {
		case tk == "--":
			if !program {
				out[i+1] = true
			}
			return out
		case !strings.HasPrefix(tk, "-") || tk == "-":
			if !program && !(tk == "" && toks[i-1] == "-i") { // sed -i '' of macOS
				out[i], program = true, true
			}
		case strings.HasPrefix(tk, "--"):
			long, _, attached := strings.Cut(tk, "=")
			switch {
			case scripted[name] && (longOption(long, "--expression") || longOption(long, "--regexp")):
				if program = true; !attached {
					i++
					out[i] = true
				}
			case scripted[name] && (longOption(long, "--file") || longOption(long, "--from-file")):
				if program = true; !attached {
					i++ // a file it reads
				}
			case slices.Contains(opts[1:], tk):
				i++
				out[i] = true
				if tk == "--arg" || tk == "--argjson" { // a name and a value
					i++
					out[i] = true
				}
			}
		default:
			// The first letter that takes a value has the rest of the word
			// for it, or the next word when it is the last.
			for k := 1; k < len(tk); k++ {
				gives := strings.IndexByte(takesProgram[name], tk[k]) >= 0
				if name == "sed" && tk[k] == 'i' {
					break // what follows is a suffix
				}
				if !gives && strings.IndexByte(opts[0], tk[k]) < 0 {
					continue
				}
				program = program || gives
				if k == len(tk)-1 {
					i++
					out[i] = !gives || tk[k] == 'e'
				}
				break
			}
		}
	}
	return out
}

// longOption reports whether given is full or short for it, as GNU programs
// allow.
func longOption(given, full string) bool { return len(given) >= 4 && strings.HasPrefix(full, given) }

// assign takes in a command that only sets variables, NAME=value, and reports
// whether it was one.
func (n *namer) assign(words []fileWord) bool {
	if len(words) > 1 && words[0].text == "export" {
		words = words[1:]
	}
	for _, w := range words {
		if !assignmentRe.MatchString(w.text) {
			return false
		}
	}
	for _, w := range words {
		name, value, _ := strings.Cut(w.text, "=")
		if delete(n.vars, name); !w.opaque && !w.braced {
			n.vars[name] = value
		}
	}
	return len(words) > 0
}

// assigned reports whether the line gives a variable a value anywhere.
func (n *namer) assigned(name string) bool { return n.settings(name) > 0 }

// settings counts the places where the line sets name. One that a loop or read
// sets counts as many, since its value is not on the line.
func (n *namer) settings(name string) int {
	q := regexp.QuoteMeta(name)
	if regexp.MustCompile(`\b(?:for|select|read|mapfile|readarray|getopts|unset|printf)\b[^;|&\n]*\b` + q + `\b|\b(?:declare|typeset|local)\s+-\w*n[^;|&\n]*=["']?` + q + `\b`).MatchString(n.all) {
		return 2
	}
	return len(regexp.MustCompile(`(?:^|[^\w$.-])`+q+`\+?=`).FindAllString(n.all, -1))
}

var wholeVar = regexp.MustCompile(`^\$(?:(\w+)|\{(\w+)\})$`)

// looped returns the words that a word made of a loop's variable stands for,
// when they are on the line and nothing else sets the variable.
func (n *namer) looped(w fileWord) ([]fileWord, bool) {
	m := wholeVar.FindStringSubmatch(w.text)
	if !w.opaque || m == nil || n.indirect {
		return nil, false
	}
	name := m[1] + m[2]
	list, ok := n.loops[name]
	if !ok || len(regexp.MustCompile(`\bfor\s+`+name+`\b`).FindAllString(n.all, -1)) != 1 ||
		regexp.MustCompile(`\b(?:select|read|mapfile|readarray|getopts|unset|printf)\b[^;|&\n]*\b`+name+`\b|(?:^|[^\w$.-])`+name+`\+?=`).MatchString(n.all) {
		return nil, false
	}
	// A value with a space or a pattern in it changes again when used bare.
	return list, !slices.ContainsFunc(list, func(e fileWord) bool {
		return e.opaque || !e.glob && strings.ContainsAny(e.text, " \t\n*?[")
	})
}

// git takes in -C, and the files named as revision:path.
func (n *namer) git(toks []string, words []fileWord, at place) place {
	for i := 1; i+1 < len(toks); i++ {
		if toks[i] == "-C" {
			at = n.enter(toks[i+1], at)
		}
	}
	for _, w := range words[1:] {
		if w.opaque && strings.Contains(w.text, ":") && (slices.Contains(toks, "show") || slices.Contains(toks, "cat-file")) {
			n.out.UnknownRead = true // git show HEAD:$f
		}
		_, file, ok := strings.Cut(w.text, ":")
		if !ok || file == "" || w.opaque || strings.Contains(w.text, "://") {
			continue
		}
		for _, d := range append([]string{n.root}, at.dirs...) {
			n.add(AbsFrom(file, d)) // it need not be on the disk
		}
	}
	return at
}

func (n *namer) enter(dir string, at place) place {
	for _, d := range slices.Clone(at.dirs) {
		if abs, ok := resolvePathArg(dir, d); ok {
			at = at.with(abs)
		} else {
			at.lost = true
		}
	}
	return at
}

// use is what a command does with an operand. When it neither reads nor
// writes the files it is given, as far as is known here, only a word that
// looks like a path is taken for one.
type use struct {
	reads, writes bool
	both          bool // what is written is read too
	dirs          bool // directories are read whole
}

// operand takes in one word that may name a file.
func (n *namer) operand(w fileWord, at place, u use) {
	reads, writes := u.reads, u.writes
	if w.opaque && strings.HasPrefix(w.text, "-") && !strings.HasPrefix(w.text, "--file=") && !strings.HasPrefix(w.text, "--from-file=") {
		return // -$N, --max=$N
	}
	if list, ok := n.looped(w); ok {
		for _, each := range list {
			n.operand(each, at, u)
		}
		return
	}
	if w.opaque {
		n.out.UnknownRead = n.out.UnknownRead || reads
		n.out.UnknownWrite = n.out.UnknownWrite || writes
		return
	}
	text, pattern := w.text, w.pattern
	if strings.HasPrefix(text, "-") || optionValue.MatchString(text) {
		// --file=.env, if=.env, -F f=@.env
		i := strings.IndexByte(text, '=')
		if i < 0 {
			return
		}
		text = text[i+1:]
		pattern = pattern[strings.IndexByte(pattern, '=')+1:]
	}
	text, pattern = strings.TrimPrefix(text, "@"), strings.TrimPrefix(pattern, "@")
	if text == "" || strings.Contains(text, "://") {
		return
	}
	add := func(p string) {
		n.add(p)
		if u.both && !slices.Contains(n.out.Copied, p) {
			n.out.Copied = append(n.out.Copied, p)
		}
		if writes && !n.wrote[p] {
			n.wrote[p] = true
			n.out.Writes = append(n.out.Writes, p)
		}
	}
	if rest, ok := strings.CutPrefix(text, "~+"); ok && (rest == "" || rest[0] == '/') && !n.assigned("PWD") {
		text, pattern = "."+rest, "."+strings.TrimPrefix(pattern, "~+")
	} else if strings.HasPrefix(text, "~") {
		if text != "~" && text[1] != '/' { // another user's home, or ~-
			n.out.UnknownRead = n.out.UnknownRead || reads
			n.out.UnknownWrite = n.out.UnknownWrite || writes
			return
		}
		if n.assigned("HOME") {
			home, ok := n.vars["HOME"]
			if !ok || n.settings("HOME") > 1 {
				n.out.UnknownRead = n.out.UnknownRead || reads
				n.out.UnknownWrite = n.out.UnknownWrite || writes
				return
			}
			if text == "~" || strings.HasPrefix(text, "~/") {
				text, pattern = home+text[1:], home+pattern[1:]
			}
		}
		if home, ok := ExpandTilde(text); ok {
			text = home
		}
		if home, ok := ExpandTilde(pattern); ok {
			pattern = home
		}
	}
	if at.lost && !rooted(text) {
		n.out.UnknownRead = n.out.UnknownRead || reads
		n.out.UnknownWrite = n.out.UnknownWrite || writes
	}
	for i, d := range at.dirs {
		if w.glob {
			found, ok := n.expand(pattern, d, u.dirs)
			for _, p := range found {
				add(p)
			}
			if !ok {
				n.out.UnknownRead = n.out.UnknownRead || reads
				n.out.UnknownWrite = n.out.UnknownWrite || writes
			}
			continue
		}
		if p := AbsFrom(text, d); (reads || writes || i > 0 || strings.ContainsAny(text, "/.")) && (!n.local || onDisk(p)) {
			add(p)
		}
	}
}

func onDisk(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func (n *namer) add(p string) {
	if !n.seen[p] {
		n.seen[p] = true
		n.out.Paths = append(n.out.Paths, p)
	}
}

// expand lists what a pattern matches from dir, as the shell would. ok is
// false when there may be more. A directory that a bare * brought in is
// left out unless dirs is set: `cat *` and `wc -l *` name every directory there
// and read none.
func (n *namer) expand(pattern, dir string, dirs bool) (out []string, ok bool) {
	if !n.local || n.blind || strings.Contains(pattern, "[[") {
		return nil, false
	}
	at := []string{dir}
	if rooted(pattern) {
		at = []string{filepath.VolumeName(dir) + string(filepath.Separator)}
	}
	parts := strings.FieldsFunc(pattern, func(r rune) bool { return r == '/' })
	for i, part := range parts {
		var next []string
		for _, d := range at {
			if !strings.ContainsAny(part, `*?[\`) {
				next = append(next, filepath.Join(d, part))
				continue
			}
			entries, err := os.ReadDir(d)
			if err != nil {
				if isDir(d) {
					return out, false // it is there and cannot be listed
				}
				continue
			}
			if n.entries += len(entries); n.entries > namedEntries {
				return out, false
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(part, ".") {
					continue
				}
				match, err := filepath.Match(strings.ReplaceAll(part, "[!", "[^"), e.Name())
				if err != nil {
					return out, false
				}
				if match && !(i == len(parts)-1 && part == "*" && e.IsDir() && !dirs) {
					next = append(next, filepath.Join(d, e.Name()))
				}
			}
		}
		at = next
	}
	return slices.DeleteFunc(at, func(p string) bool { return !onDisk(p) }), true
}

// fileReaders are the commands that print, copy or send what is in the
// files they are given.
var fileReaders = setOf("cat", "bat", "tac", "rev", "nl", "head", "tail", "less", "more", "od", "xxd", "hexdump", "strings",
	"base64", "base32", "grep", "egrep", "fgrep", "zgrep", "rg", "ag", "ack", "sed", "awk", "gawk", "mawk", "cut", "sort", "uniq",
	"fold", "fmt", "paste", "join", "comm", "diff", "cmp", "cp", "mv", "ln", "install", "tar", "zip", "gzip", "zcat", "bzip2", "xz", "zstd",
	"dd", "jq", "yq", "column", "openssl", "scp", "rsync", "source", ".", "wc", "md5sum", "sha1sum", "sha256sum", "sha512sum", "cksum")

// readsFiles is for a command whose operands are not on the line.
func readsFiles(name string) bool { return fileReaders[name] || name == "perl" || name == "ruby" }

// scripted are those whose first operand is a program and not a file.
var scripted = setOf("grep", "egrep", "fgrep", "zgrep", "rg", "ag", "ack", "sed", "awk", "gawk", "mawk", "jq", "yq")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, s := range names {
		m[s] = true
	}
	return m
}

// fileWord is one word of a command as the shell passes it.
type fileWord struct {
	text string
	// pattern is text with the characters that are not part of a pattern
	// (they were quoted) escaped; glob says that some are.
	pattern string
	glob    bool
	opaque  bool // it holds a variable or a command's output
	braced  bool // it is one of those that braces made
}

type fileRedirect struct {
	op string
	to fileWord
}

func texts(words []fileWord) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.text
	}
	return out
}

var (
	optionValue = regexp.MustCompile(`^[A-Za-z_][\w-]*=`)
	shellVar    = regexp.MustCompile(`^\$(?:\{(\w+)\}|([A-Za-z_]\w*))`)
	anyVar      = regexp.MustCompile(`^\$[\w{(@*#?!$-]`)
)

// fileWords splits a segment into its words and its redirections. Words
// does the first of these and loses what was quoted, which is what tells
// `cat .en*` from `cat '.en*'`.
func (n *namer) fileWords(seg string, at place) (words []fileWord, redirs []fileRedirect) {
	kind := lexPiece(seg).kind
	plain := func(i int, set string) bool {
		return i < len(seg) && kind[i] == lexPlain && strings.IndexByte(set, seg[i]) >= 0
	}
	for i := 0; i < len(seg); {
		if plain(i, " \t\n") || kind[i] == lexJoin {
			i++
			continue
		}
		from := i
		for i < len(seg) && !plain(i, " \t\n<>") {
			i++
		}
		piece := seg[from:i]
		if !plain(i, "<>") || i > from && strings.Trim(piece, "0123456789") != "" {
			words = append(words, n.readWord(piece, kind[from:i], at)...)
		}
		if !plain(i, "<>") {
			continue
		}
		from = i
		for plain(i, "<>|&") {
			i++
		}
		if seg[from:i] == "<<" && plain(i, "-") {
			i++
		}
		op := seg[from:i]
		for plain(i, " \t") {
			i++
		}
		from = i
		for i < len(seg) && !plain(i, " \t\n<>") {
			i++
		}
		if to := n.readWord(seg[from:i], kind[from:i], at); len(to) > 0 {
			redirs = append(redirs, fileRedirect{op, to[0]})
		}
	}
	return words, redirs
}

// readWord reads one word, still quoted. Braces can make several of it.
func (n *namer) readWord(s string, kind []lexKind, at place) []fileWord {
	if s == "" {
		return nil
	}
	if strings.Contains(s, "{") {
		if many, ok := expandBraces(s, kind); !ok {
			return []fileWord{{text: s, pattern: s, opaque: true}}
		} else if many != nil {
			out := make([]fileWord, len(many))
			for i, t := range many { // what was quoted is no longer known
				out[i] = fileWord{text: t, pattern: t, glob: strings.ContainsAny(t, "*?["), opaque: strings.Contains(t, "$"), braced: true}
			}
			return out
		}
	}
	var text, pattern strings.Builder
	w := fileWord{}
	double := false
	both := func(t string, quoted bool) {
		text.WriteString(t)
		for _, c := range []byte(t) {
			if quoted && strings.IndexByte(`*?[]\`, c) >= 0 {
				pattern.WriteByte('\\')
			}
			pattern.WriteByte(c)
		}
	}
	for i := 0; i < len(s); i++ {
		c, k := s[i], kind[i]
		escaped := i > 0 && kind[i-1] == lexMark && s[i-1] == '\\'
		live := k == lexPlain || k == lexInner || k == lexQuoted && double && !escaped
		switch {
		case k == lexJoin:
		case k == lexMark:
			if c == '"' {
				double = !double
			}
		case k == lexAnsi && c == '\\' && i+1 < len(s):
			var b strings.Builder
			i = ansiEscape(s, i+1, &b)
			both(b.String(), true)
		case c == '$' && live && anyVar.MatchString(s[i:]):
			if m := shellVar.FindStringSubmatch(s[i:]); m != nil {
				bare := k == lexPlain || k == lexInner && !double
				// Unquoted, a value is split into words and expanded.
				if v, ok := n.value(m[1]+m[2], at); ok && !(bare && strings.ContainsAny(v, " \t\n")) {
					both(v, !bare)
					w.glob = w.glob || bare && strings.ContainsAny(v, "*?[")
					i += len(m[0]) - 1
					continue
				}
			}
			w.opaque = true
			both("$", true)
		default:
			w.glob = w.glob || k == lexPlain && strings.IndexByte("*?[", c) >= 0
			both(string([]byte{c}), k != lexPlain)
		}
	}
	w.text, w.pattern = text.String(), pattern.String()
	return []fileWord{w}
}

// value is that of the few variables a line can be judged with: those it sets
// once, to text that is on it, and some that every shell has.
func (n *namer) value(name string, at place) (string, bool) {
	if k := n.settings(name); k > 0 {
		v, ok := n.vars[name]
		return v, ok && k == 1 && !n.indirect && name != "PWD"
	}
	switch name {
	case "HOME":
		home, err := os.UserHomeDir()
		return home, err == nil
	case "TMPDIR":
		return os.TempDir(), true
	case "PWD":
		if len(at.dirs) == 1 && !at.lost {
			return at.dirs[0], true
		}
	}
	return "", false
}
