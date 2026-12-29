package shell

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Making a filesystem destroys what was there. On an image file that is
// ordinary work, on a device it is the disk. It is allowed only when the
// line shows it to be help output or to name a plain file; every form not
// read here stays refused.

const formatsFS = "formats a filesystem"

var (
	formatter = regexp.MustCompile(`^(mkfs(\.\w+)?|mke2fs|mkdosfs)\b`)
	// formatterMention finds one anywhere in a line.
	formatterMention = regexp.MustCompile(`\b(mkfs|mke2fs|mkdosfs)\b`)
)

var helpFlags = map[string]bool{"--help": true, "--version": true, "-V": true, "-h": true}

// formatOptions are the options one tool is known to take: flags stand
// alone, valued take an argument. An option in neither is refused, so
// those that name another device or file to write (-J, -z) are left out.
type formatOptions struct {
	flags, valued string
	long          map[string]bool // true when it takes an argument
	size          bool            // a size may follow the target
}

var (
	extOptions = formatOptions{flags: "FqvnSjDcKV", valued: "bCgGiINmoOEtTLMrUedl", size: true}
	fatOptions = formatOptions{flags: "aAcCIv", valued: "bDfFghilmMnrRsS", size: true,
		long: map[string]bool{"--invariant": false, "--mbr": false, "--offset": true, "--variant": true, "--codepage": true}}
)

var toolOptions = map[string]formatOptions{
	"mke2fs": extOptions, "mkfs.ext2": extOptions, "mkfs.ext3": extOptions, "mkfs.ext4": extOptions,
	"mkfs.vfat": fatOptions, "mkfs.fat": fatOptions, "mkfs.msdos": fatOptions, "mkdosfs": fatOptions,
}

var sizeWord = regexp.MustCompile(`^\d+[sbkKmMgGtT]?$`)

// formatTarget reads a formatter's words. help is a call that only prints;
// otherwise target is the one path it formats. ok is false for any other
// form. A tool not in toolOptions, mkfs itself among them, may be given a
// path and nothing else.
func formatTarget(toks []string) (target string, help, ok bool) {
	name, args := toks[0], withoutRedirects(toks)[1:]
	if len(args) > 0 && !slices.ContainsFunc(args, func(a string) bool { return !helpFlags[a] }) {
		return "", true, true
	}
	// An expansion can turn into options, or into another target.
	if slices.ContainsFunc(args, func(a string) bool { return strings.ContainsAny(a, "$`*?[{") }) {
		return "", false, false
	}
	if name == "mkfs" && len(args) > 0 {
		kind, rest := "", args
		switch {
		case (args[0] == "-t" || args[0] == "--type") && len(args) > 1:
			kind, rest = args[1], args[2:]
		case strings.HasPrefix(args[0], "--type="):
			kind, rest = strings.TrimPrefix(args[0], "--type="), args[1:]
		}
		if kind != "" {
			name, args = "mkfs."+kind, rest
		}
	}
	options := toolOptions[name]
	var operands []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			operands = append(operands, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "--"):
			long, _, attached := strings.Cut(a, "=")
			valued, known := options.long[long]
			if !known {
				return "", false, false
			}
			if valued && !attached {
				i++
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for j := 1; j < len(a); j++ {
				if strings.IndexByte(options.valued, a[j]) >= 0 {
					if j == len(a)-1 {
						i++
					}
					break
				}
				if strings.IndexByte(options.flags, a[j]) < 0 {
					return "", false, false
				}
			}
		default:
			operands = append(operands, a)
		}
	}
	if len(operands) == 2 && options.size && sizeWord.MatchString(operands[1]) {
		operands = operands[:1]
	}
	if len(operands) != 1 {
		return "", false, false
	}
	return operands[0], false, true
}

// formatRisk grades a command whose name is a formatter's.
func formatRisk(toks []string, seg, root, cwd string, cwdKnown bool) (Risk, string) {
	if hidesWords(seg) {
		return RiskCatastrophic, formatsFS
	}
	target, help, ok := formatTarget(toks)
	switch {
	case !ok:
		return RiskCatastrophic, formatsFS
	case help:
		return RiskOrdinary, ""
	}
	// ~ and .. are resolved by the shell and the kernel in ways the text
	// does not show.
	if strings.HasPrefix(target, "~") || slices.Contains(strings.Split(filepath.ToSlash(target), "/"), "..") ||
		!rooted(target) && (!cwdKnown || cwd == "") {
		return RiskCatastrophic, formatsFS
	}
	if !plainFile(AbsFrom(target, cwd)) {
		return RiskCatastrophic, formatsFS + ": " + target + " may be a device"
	}
	return judgeWrite("formats", target, root, cwd, cwdKnown)
}

// plainFile reports a path that is a regular file, or nothing yet, and
// does not lead into /dev, /proc or /sys by its name or through a link.
func plainFile(abs string) bool {
	if info, err := os.Lstat(abs); err == nil {
		if !info.Mode().IsRegular() {
			return false
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	// Follow the links of the part of the path that exists.
	real := abs
	for dir, rest := abs, ""; ; dir, rest = filepath.Dir(dir), filepath.Join(filepath.Base(dir), rest) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			real = filepath.Join(resolved, rest)
			break
		}
		if info, lerr := os.Lstat(dir); lerr == nil && info.Mode()&fs.ModeSymlink != 0 || dir == filepath.Dir(dir) {
			return false // a link that leads nowhere yet
		}
	}
	for _, p := range []string{abs, real} {
		p = filepath.ToSlash(strings.TrimPrefix(p, filepath.VolumeName(p)))
		top, _, _ := strings.Cut(strings.TrimLeft(p, "/"), "/")
		if top == "dev" || top == "proc" || top == "sys" {
			return false
		}
	}
	return true
}

// formatterWords is a command from its formatter on, looking behind any
// wrappers, or nil when it runs none.
func formatterWords(toks []string) []string {
	toks = commandWords(toks)
	for n := 0; n <= MaxWrapperDepth && len(toks) > 0; n++ {
		if formatter.MatchString(toks[0]) {
			return toks
		}
		if toks[0] == "env" {
			toks, _, _ = envWrapped(toks)
		} else if _, ok := wrapperArgFlags[toks[0]]; ok || toks[0] == "nohup" || toks[0] == "command" || toks[0] == "builtin" || toks[0] == "unbuffer" {
			toks = wrapped(toks)
		} else {
			return nil
		}
		toks = commandWords(toks)
	}
	return nil
}

// movesFormatter reports a sudo that runs a formatter in another
// directory or root than the line shows.
func movesFormatter(toks []string) bool {
	// Looked for anywhere: -R is not among the options wrapped knows to
	// take an argument, so it would take the directory for the command.
	if toks[0] != "sudo" {
		return false
	}
	at := slices.IndexFunc(toks, func(w string) bool { return formatter.MatchString(path.Base(w)) })
	// Only sudo's own options: -D and -R mean other things to a formatter.
	return at > 0 && slices.ContainsFunc(toks[1:at], func(w string) bool {
		return strings.HasPrefix(w, "--ch") || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.ContainsAny(w, "DR")
	})
}

// retargets matches what can make a name on the same line stand for a
// device, or move the shell unseen.
var retargets = regexp.MustCompile(`(^|[\s;&|('"/])(ln|link|mknod|mount|losetup|mv|rsync|tar|unzip|eval|source)\s|` +
	`(^|[;&|\n(])\s*\.\s|symlink|CDPATH|(builtin|command)\s+cd\b|` +
	`(^|[\s;&|('"/])cp\s+(\S+\s+)*-(-archive|-symbolic|-recursive|[a-zA-Z]*[adPRrs])`)

// formatsRetargeted reports a line that makes a filesystem and also does
// something that can change what its target names.
func formatsRetargeted(command string) bool {
	if !formatterMention.MatchString(command) || !retargets.MatchString(command) {
		return false
	}
	lines := append([]string{command}, substitutions(command)...)
	for _, line := range lines {
		for _, seg := range Segments(line) {
			toks, _ := commandArgs(seg)
			words := commandWords(toks)
			if len(words) == 0 {
				continue
			}
			inner, shell := shellCommand(words)
			if words[0] == "eval" {
				inner, shell = strings.Join(words[1:], " "), true
			}
			if shell && formatterMention.MatchString(inner) {
				return true
			}
			if found := formatterWords(words); found != nil {
				if _, help, _ := formatTarget(found); !help {
					return true
				}
			}
		}
	}
	return false
}
