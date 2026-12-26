package agent

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

// This file decides, in code and before any model is asked, which shell
// commands the approver model may be asked about at all (see approver.go).
// It is the floor of that feature: a model can be wrong or be talked into
// an answer, so everything here goes to the user whatever a model would
// say. Every doubt is a no. It reads a much smaller language than the
// shell does — plain words, quotes, pipes, && || ; and output
// redirections — and refuses the rest, so that what it judged and what
// bash runs cannot differ.

// approverMaxCommand is the longest command a model is asked about.
const approverMaxCommand = 1000

// gateCommand is one simple command of a line: its words, quotes
// removed, and whether it reads from a pipe.
type gateCommand struct {
	words []string
	piped bool
}

// plainLine reads command in that small language. ok is false for anything
// else: an expansion, a substitution, a backslash, a subshell or group, a
// background &, input redirection, a here-document, a comment.
func plainLine(command string) (cmds []gateCommand, targets []string, ok bool) {
	var (
		cur                gateCommand
		word               strings.Builder
		inWord, quotedWord bool
		redirect           bool // the next word is a redirection's target
		quote              byte
	)
	endWord := func() {
		if !inWord {
			return
		}
		if redirect {
			targets = append(targets, word.String())
			redirect = false
		} else {
			cur.words = append(cur.words, word.String())
		}
		word.Reset()
		inWord, quotedWord = false, false
	}
	endCommand := func(pipe bool) bool {
		endWord()
		if redirect || len(cur.words) == 0 {
			return false
		}
		cmds = append(cmds, cur)
		cur = gateCommand{piped: pipe}
		return true
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		var next byte
		if i+1 < len(command) {
			next = command[i+1]
		}
		// Printable ASCII only: a newline, a tab, an escape or a
		// look-alike letter is for the user to see.
		if c < 0x20 || c >= 0x7f || c == '$' || c == '`' || c == '\\' {
			return nil, nil, false
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote, inWord, quotedWord = c, true, true
		case ' ':
			endWord()
		case ';':
			if !endCommand(false) {
				return nil, nil, false
			}
		case '|':
			pipe := next != '|'
			if !pipe {
				i++
			}
			if next == '&' || !endCommand(pipe) {
				return nil, nil, false
			}
		case '&':
			if next != '&' || !endCommand(false) {
				return nil, nil, false
			}
			i++
		case '>':
			// 2>&1 and >&2 join streams; a digit right before > is the
			// stream's number, not a word.
			if inWord && !quotedWord && (word.String() == "1" || word.String() == "2") {
				word.Reset()
				inWord = false
			}
			endWord()
			if redirect {
				return nil, nil, false
			}
			if next == '&' {
				if i+2 >= len(command) || command[i+2] != '1' && command[i+2] != '2' ||
					i+3 < len(command) && !strings.ContainsRune(" ;|&", rune(command[i+3])) {
					return nil, nil, false
				}
				i += 2
				continue
			}
			if next == '>' {
				i++
			} else if next == '|' {
				return nil, nil, false
			}
			redirect = true
		case '<', '(', ')', '{', '}', '!':
			return nil, nil, false
		case '#', '~':
			// A comment is text for a reader and not for the shell; a
			// leading ~ is somebody's home.
			if !inWord || c == '~' && strings.ContainsAny(word.String()[max(0, word.Len()-1):], "=:") {
				return nil, nil, false
			}
			word.WriteByte(c)
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, nil, false
	}
	endWord()
	if redirect {
		return nil, nil, false
	}
	if len(cur.words) > 0 {
		cmds = append(cmds, cur)
	} else if cur.piped || len(cmds) == 0 {
		return nil, nil, false
	}
	return cmds, targets, true
}

// approverGate is why command must go to the user, or "" when a model may
// be asked about it. root is the workspace; sensitive names what a path is
// when changing it needs the user (Agent.sensitivePath), "" otherwise.
// fresh reports a file changed since the session began (approverfresh.go).
func approverGate(command, root string, sensitive func(string) string, fresh func(string) bool) string {
	switch {
	case root == "":
		return "no workspace"
	case strings.TrimSpace(command) == "":
		return "empty command"
	case len(command) > approverMaxCommand:
		return "long command"
	}
	cmds, targets, ok := plainLine(command)
	if !ok || !shell.Understood(command) {
		return "shell syntax beyond plain commands"
	}
	if _, n := secret.Redact(command); n > 0 {
		return "holds a credential"
	}
	if risk, why := shell.Classify(command, root); risk != shell.RiskOrdinary {
		return why
	}
	if strings.Contains(command, "://") {
		return "names a URL"
	}
	g := gate{root: root, dir: root, sensitive: sensitive, fresh: fresh}
	for i, c := range cmds {
		if why := g.command(c, i == 0); why != "" {
			return why
		}
	}
	for _, t := range targets {
		if why := g.path(t); why != "" {
			return why
		}
		if g.exists(t) {
			return "writes over " + t
		}
	}
	// The repository's own splitter reads the line as well: a program it
	// finds that the reading above missed is held to the same list.
	byPath := map[string]bool{} // scripts named by a path, judged above
	for _, c := range cmds {
		for _, w := range c.words {
			if strings.Contains(w, "/") {
				byPath[path.Base(w)] = true
			}
		}
	}
	for _, argv := range shell.Argvs(command) {
		if len(argv) > 0 && !strings.ContainsAny(argv[0], "=/") && argv[0] != "timeout" && argv[0] != "time" && !byPath[argv[0]] && !mayAsk(argv[0]) {
			return argv[0] + " is for the user to approve"
		}
	}
	return ""
}

type gate struct {
	root, dir string // the workspace, and where relative paths start
	sensitive func(string) string
	fresh     func(string) bool
}

// safeEnv are the variables a command may set for itself. Any other one
// can change what runs (PATH, LD_PRELOAD, GIT_SSH_COMMAND, GOFLAGS).
var safeEnv = map[string]bool{
	"CGO_ENABLED": true, "GOOS": true, "GOARCH": true, "NODE_ENV": true, "CI": true,
	"RUST_BACKTRACE": true, "FORCE_COLOR": true, "NO_COLOR": true,
}

var (
	envWord     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\+?=(.*)$`)
	plainValue  = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)
	duration    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?[smh]?$`)
	versionTail = regexp.MustCompile(`[0-9.]+$`)
)

// programName is a program as the lists below name it: its base name,
// lower-cased, without .exe.
func programName(word string) string {
	return strings.TrimSuffix(strings.ToLower(path.Base(filepath.ToSlash(word))), ".exe")
}

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// approvable are the programs a model may be asked about: readers, simple
// file tools and well-known build, test and format tools. A program not
// named here goes to the user, as no list of bad ones could be complete.
// A script of the project, named by its path, is judged by runsFresh.
var approvable = wordSet(`
	ls cat head tail wc grep egrep fgrep rg sort uniq cut tr diff cmp comm file stat du df basename dirname realpath readlink
	pwd echo printf true false test date seq sleep which tree jq column nl tac paste join fold rev md5sum sha1sum sha256sum cksum
	base64 base32 xxd find sed awk gawk mawk nawk
	cd mkdir touch cp mv ln tee chmod
	git go gofmt gofumpt goimports golangci-lint staticcheck
	npm pnpm yarn bun deno node nodejs tsc prettier eslint jest vitest biome
	python pypy pytest ruff black mypy flake8 isort pyright pylint uv poetry
	cargo rustfmt make gmake just mvn mvnw gradle gradlew dotnet swift
	perl ruby php lua tclsh rscript julia composer bundle mix rspec rubocop phpunit
	clang-format shellcheck shfmt ctest
`)

// mayAsk reports whether word names an approvable program. Case counts:
// on most systems Make is another program than make.
func mayAsk(word string) bool {
	name := strings.TrimSuffix(path.Base(word), ".exe")
	return approvable[name] || approvable[versionTail.ReplaceAllString(name, "")]
}

// command is why one simple command must go to the user, or "".
func (g *gate) command(c gateCommand, first bool) string {
	words := c.words
	for len(words) > 0 {
		m := envWord.FindStringSubmatch(words[0])
		if m == nil {
			break
		}
		if !safeEnv[m[1]] || !plainValue.MatchString(m[2]) {
			return "sets " + m[1]
		}
		words = words[1:]
	}
	// timeout and time only bound or measure what follows them.
	for len(words) > 0 {
		if w := words[0]; w == "timeout" && len(words) > 2 && duration.MatchString(words[1]) {
			words = words[2:]
		} else if w == "time" && len(words) > 1 && !strings.HasPrefix(words[1], "-") {
			words = words[1:]
		} else {
			break
		}
	}
	if len(words) == 0 {
		return "no command"
	}
	prog, args := words[0], words[1:]
	name := programName(prog)
	if !strings.Contains(prog, "/") && !mayAsk(prog) {
		return prog + " is for the user to approve"
	}
	if strings.ContainsAny(prog, "*?[=") {
		return "the program is not spelled out"
	}
	if strings.Contains(prog, "/") {
		if why := g.path(prog); why != "" {
			return why
		}
		if filepath.IsAbs(prog) {
			return "a program named by an absolute path"
		}
	}
	if name == "cd" || name == "pushd" || name == "popd" {
		// Only a first cd into the workspace: what follows is judged from
		// there.
		if name != "cd" || !first || len(args) != 1 || strings.HasPrefix(args[0], "-") {
			return "changes directory"
		}
		if why := g.path(args[0]); why != "" {
			return why
		}
		if filepath.IsAbs(args[0]) {
			g.dir = filepath.Clean(args[0])
		} else {
			g.dir = filepath.Join(g.dir, args[0])
		}
		return ""
	}
	if why := programRule(name, args, c.piped); why != "" {
		return why
	}
	for _, a := range args {
		if why := g.path(a); why != "" {
			return why
		}
	}
	if why := g.overwrites(name, args); why != "" {
		return why
	}
	return g.runsFresh(prog, name, args)
}

// exists reports whether there is something at p already; what cannot be
// told counts as there.
func (g *gate) exists(p string) bool {
	if p == "/dev/null" {
		return false
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(g.dir, p)
	}
	_, err := os.Lstat(p)
	return !os.IsNotExist(err)
}

// overwrites is why a command that puts files somewhere must go to the
// user: a file is there already, or it cannot be told.
func (g *gate) overwrites(name string, args []string) string {
	var words []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	switch name {
	case "tee":
		for _, w := range words {
			if g.exists(w) {
				return "writes over " + w
			}
		}
	case "cp", "mv", "ln":
		if len(words) < 2 || slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "--t") || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "t")
		}) {
			return name + " with these arguments is for the user to approve"
		}
		from, to := words[:len(words)-1], words[len(words)-1]
		if !g.exists(to) {
			return ""
		}
		at := to
		if !filepath.IsAbs(at) {
			at = filepath.Join(g.dir, at)
		}
		if st, err := os.Stat(at); err != nil || !st.IsDir() {
			return "writes over " + to
		}
		for _, f := range from {
			if strings.ContainsAny(f, "*?[") || g.exists(filepath.Join(at, filepath.Base(f))) {
				return "may write over files in " + to
			}
		}
	}
	return ""
}

// secretName is a file that holds credentials or starts CI by its name.
var secretName = regexp.MustCompile(`^(credentials?(\..*)?|secrets?(\..*)?|id_(rsa|dsa|ecdsa|ed25519).*|.*\.(pem|key|p12|pfx|keystore)|authorized_keys|known_hosts|netrc|jenkinsfile|azure-pipelines\.ya?ml|hooks)$`)

// path is why one argument or redirection target must go to the user, or
// "". Every argument is read as a possible path, and so is the value of
// --flag=value, of -ovalue and of name=value.
func (g *gate) path(word string) string {
	values := []string{word}
	// @file and rev:path name a file too.
	if at, ok := strings.CutPrefix(word, "@"); ok {
		values = append(values, at)
	}
	if _, v, ok := strings.Cut(word, ":"); ok {
		values = append(values, v)
	}
	if _, v, ok := strings.Cut(word, "="); ok {
		values = append(values, v)
	}
	if len(word) > 2 && word[0] == '-' && word[1] != '-' {
		values = append(values, word[2:])
	}
	for _, v := range slices.Clone(values) {
		if strings.ContainsAny(v, "*?[") && !filepath.IsAbs(v) {
			found, _ := filepath.Glob(filepath.Join(g.dir, v))
			values = append(values, found...)
		}
	}
	for _, v := range values {
		if v == "" || v == "/dev/null" || strings.HasPrefix(v, "-") {
			continue
		}
		abs := filepath.Clean(v)
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(g.dir, abs)
		}
		if strings.HasPrefix(v, "~") || slices.Contains(strings.Split(filepath.ToSlash(v), "/"), "..") {
			return "reaches outside its directory: " + v
		}
		if why := g.place(abs); why != "" {
			return why
		}
		// A link inside the workspace can point anywhere.
		if _, err := os.Lstat(abs); err == nil {
			real, err := filepath.EvalSymlinks(abs)
			if err != nil {
				return "a link that leads nowhere: " + v
			}
			root, err := filepath.EvalSymlinks(g.root)
			if err != nil {
				return "no workspace"
			}
			rel, err := filepath.Rel(root, real)
			if err != nil {
				return "outside the workspace: " + v
			}
			if why := g.place(filepath.Join(g.root, rel)); why != "" {
				return why
			}
		}
	}
	return ""
}

// place judges a cleaned absolute path: inside the workspace, and naming
// no dot file (.git, .env, shell startup files, CI and janetcode's own
// settings are all dot files), credential, hook or protected path.
func (g *gate) place(abs string) string {
	rel, err := filepath.Rel(g.root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "outside the workspace: " + abs
	}
	if rel == "." {
		return ""
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		part = strings.ToLower(part)
		if strings.HasPrefix(part, ".") && part != ".gitignore" && part != "..." {
			return "a dot file: " + rel
		}
		if secretName.MatchString(part) {
			return "a credential, hook or CI file: " + rel
		}
	}
	if what := g.sensitive(abs); what != "" {
		return what + ": " + rel
	}
	return ""
}
