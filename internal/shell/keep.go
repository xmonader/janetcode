package shell

import (
	"path/filepath"
	"slices"
	"strings"
)

// Changes reports the first way a command line, run from the directory
// from, would change the tree kept: a cd into it, a program told to work
// there (git -C, make -C, tar -C, patch -d), or a write target inside it.
// Reading it and running something out of it are not changes. from and
// what lies under it are never part of kept.
//
// It reads the command as the classifier does, so it sees what is written
// in the line: not what a script or a program writes on its own, nor a
// path the shell only builds at run time. It guards against a mistake; a
// sandbox is what confines a command.
func Changes(command, from, kept string) (path string, ok bool) {
	k := keeper{from: realName(filepath.Clean(from)), kept: realName(filepath.Clean(kept))}
	for _, text := range readings(WindowsPaths(command)) {
		k.line(text, k.from, true, 0)
	}
	return k.found, k.found != ""
}

type keeper struct {
	from, kept, found string
}

// judge takes one word naming a path that would be written, from cwd.
// itself says the command acts on the name and not on what a link there
// leads to, as rm and mv do.
func (k *keeper) judge(word, cwd string, known, itself bool) {
	if k.found != "" || word == "" || nullDevice(word) {
		return
	}
	word = strings.NewReplacer("${PWD}", cwd, "$PWD", cwd).Replace(word)
	// A pattern writes in the directory its fixed part names.
	if i := strings.IndexAny(word, "*?["); i >= 0 {
		word = word[:strings.LastIndexByte(word[:i], '/')+1]
		if word == "" {
			word = "."
		}
		itself = false
	}
	if !known && !rooted(word) && !strings.HasPrefix(word, "~") && !strings.HasPrefix(word, "$HOME") {
		return
	}
	abs, ok := resolvePathArg(word, cwd)
	if !ok {
		return
	}
	real := realName(abs)
	if itself {
		real = filepath.Join(realName(filepath.Dir(abs)), filepath.Base(abs))
	}
	for _, p := range []string{abs, real} {
		if under(p, k.kept) && !under(p, k.from) && !under(real, k.from) {
			k.found = abs
			return
		}
	}
}

func under(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (k *keeper) line(command, cwd string, known bool, depth int) {
	if depth > MaxWrapperDepth {
		return
	}
	command = ifsRe.ReplaceAllString(command, " ")
	entryCwd, entryKnown := cwd, known
	inCase := false
	for _, seg := range Segments(command) {
		toks, _ := commandArgs(seg)
		if dir, ok, isCd := cdTokens(toks, cwd, known); isCd {
			cwd, known = dir, ok
			if ok {
				k.judge(dir, dir, true, false)
			}
			continue
		}
		k.command(seg, toks, cwd, known, depth)
		var arm []string
		if arm, inCase = caseArm(toks, inCase); len(arm) > 0 {
			k.command(seg, arm, cwd, known, depth)
		}
	}
	for _, body := range substitutions(command) {
		k.line(body, entryCwd, entryKnown, depth+1)
	}
}

func (k *keeper) command(seg string, toks []string, cwd string, known bool, depth int) {
	if depth > MaxWrapperDepth {
		return
	}
	// GIT_DIR=... before a command points git at another repository.
	for _, w := range toks {
		name, v, has := strings.Cut(w, "=")
		if has && (name == "GIT_DIR" || name == "GIT_WORK_TREE") {
			k.judge(v, cwd, known, false)
		}
	}
	toks = commandWords(toks)
	for _, t := range redirectTargets(strings.TrimSpace(seg)) {
		k.judge(t, cwd, known, false)
	}
	if len(toks) == 0 {
		return
	}
	switch toks[0] {
	case "sudo", "doas", "nice", "nohup", "time", "command", "exec", "builtin", "stdbuf", "unbuffer", "timeout", "xargs",
		"setsid", "ionice", "taskset", "chrt", "busybox":
		k.command("", wrapped(toks), cwd, known, depth+1)
	case "env":
		inner, chdir, _ := envWrapped(toks)
		if chdir != "" {
			k.judge(chdir, cwd, known, false)
		}
		k.command("", inner, cwd, known, depth+1)
	case "sh", "bash", "zsh", "dash", "ksh":
		if line, ok := shellCommand(toks); ok {
			k.line(line, cwd, known, depth+1)
		}
	case "eval":
		k.line(strings.Join(toks[1:], " "), cwd, known, depth+1)
	case "find":
		starts, deletes, writes, execs := findCommand(toks)
		for _, ex := range execs {
			sub := slices.DeleteFunc(slices.Clone(ex), func(w string) bool { return w == "{}" })
			k.command("", sub, cwd, known, depth+1)
			// What it runs on the files it finds changes them where they are.
			if len(sub) > 0 && mutators[filepath.Base(sub[0])] && !copies[filepath.Base(sub[0])] {
				writes = append(writes, starts...)
			}
		}
		if deletes {
			writes = append(writes, starts...)
		}
		for _, w := range writes {
			k.judge(w, cwd, known, false)
		}
	case "git":
		k.options(toks[1:], cwd, known, "-C", "--git-dir", "--work-tree")
	case "make", "gmake":
		k.options(toks[1:], cwd, known, "-C", "--directory")
	case "patch":
		k.options(toks[1:], cwd, known, "-d", "--directory")
	case "unzip":
		k.options(toks[1:], cwd, known, "-d")
	case "tar":
		if extracts(toks[1:]) {
			k.options(toks[1:], cwd, known, "-C", "--directory")
		}
	}
	if mutators[toks[0]] {
		targets := mutatorTargets(toks)
		// A copy and a link read their sources and write the last word.
		if copies[toks[0]] && len(targets) > 0 {
			if len(outputPaths(toks)) > 0 {
				targets = nil
			} else {
				targets = targets[len(targets)-1:]
			}
		}
		itself := toks[0] == "rm" || toks[0] == "mv" || toks[0] == "unlink"
		for _, t := range targets {
			k.judge(t, cwd, known, itself)
		}
	}
	for _, t := range outputPaths(toks) {
		k.judge(t, cwd, known, false)
	}
}

var copies = map[string]bool{"cp": true, "rsync": true, "install": true, "ln": true}

// options judges the arguments of the named options, as "-C dir", "-Cdir"
// and "--git-dir=dir".
func (k *keeper) options(args []string, cwd string, known bool, names ...string) {
	for i, a := range args {
		for _, n := range names {
			switch v, attached := strings.CutPrefix(a, n); {
			case a == n && i+1 < len(args):
				k.judge(args[i+1], cwd, known, false)
			case !attached || v == "":
			case strings.HasPrefix(n, "--"):
				if dir, ok := strings.CutPrefix(v, "="); ok {
					k.judge(dir, cwd, known, false)
				}
			default:
				k.judge(v, cwd, known, false)
			}
		}
	}
}

func extracts(args []string) bool {
	for i, a := range args {
		if a == "--extract" || a == "--get" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") || i == 0) && strings.Contains(a, "x") {
			return true
		}
	}
	return false
}
