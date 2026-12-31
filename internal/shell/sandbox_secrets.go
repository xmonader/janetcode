package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/xdg"
)

// secretHomes are the places under the home directory that hold keys and
// logins. Reads are broad in every profile, because toolchains live all over
// the disk; these are the exception. A command the model writes has no use
// for a private key, and what it prints goes to the model's provider.
var secretHomes = []string{
	".ssh", ".aws", ".gnupg", ".azure", ".kube", ".okta", ".vault-token", ".netrc", ".npmrc", ".pypirc", ".pgpass",
	".git-credentials", ".docker/config.json", ".config/gcloud", ".config/gh", ".config/git/credentials",
	".claude.json", ".claude/.credentials.json", ".codex/auth.json", ".terraform.d/credentials.tfrc.json", ".terraformrc",
}

// hiddenPath is one existing secret, by the name it resolves to.
type hiddenPath struct {
	path string
	dir  bool
	// shown is what stays readable inside: what ssh needs beside the keys,
	// which an agent can hold, so that git push over ssh works; and skills,
	// whose scripts commands are meant to run.
	shown []string
	// denied is one a deny rule names. It lies in the project, where an
	// empty stand-in would be committed as the file's new content, so what
	// stands in for it cannot be opened.
	denied bool
	// held are the directories above it that may not be renamed, because
	// the rule knows it by where it lies.
	held []string
}

// DeniedPath is a file or directory a sandboxed command may not read.
type DeniedPath struct {
	Path string // without links
	Dir  bool
	// ByPlace is set when the rule names more than the last part of the
	// path, so that moving a directory above it would lose it.
	ByPlace bool
}

// SetDenied tells the sandbox which files the deny rules keep from commands.
// It is asked before each one, so a rule added meanwhile holds from the next
// command on. An error keeps the command from running.
func (s *Sandbox) SetDenied(find func(root string, extra []string) ([]DeniedPath, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denied = find
}

// deniedPaths is what the deny rules hide from a command run in root.
func (s *Sandbox) deniedPaths(root string, extra []string) ([]hiddenPath, error) {
	s.mu.Lock()
	find := s.denied
	s.mu.Unlock()
	if find == nil {
		return nil, nil
	}
	paths, err := find(root, extra)
	if err != nil {
		return nil, err
	}
	var out []hiddenPath
	for _, p := range paths {
		h := hiddenPath{path: p.Path, dir: p.Dir, denied: true}
		if p.ByPlace {
			for _, r := range append([]string{root}, extra...) {
				if r, err := filepath.EvalSymlinks(r); err == nil && within(r, p.Path) {
					for d := filepath.Dir(p.Path); d != r && within(r, d); d = filepath.Dir(d) {
						h.held = append(h.held, d)
					}
				}
			}
		}
		out = append(out, h)
	}
	return prune(out), nil
}

// prune leaves out what lies in a directory that is hidden anyway: nothing
// can be mounted in there any more.
func prune(hidden []hiddenPath) []hiddenPath {
	return slices.DeleteFunc(slices.Clone(hidden), func(h hiddenPath) bool {
		return slices.ContainsFunc(hidden, func(o hiddenPath) bool { return o.dir && o.path != h.path && within(o.path, h.path) })
	})
}

// withDenied joins the secrets of this machine with what deny rules name. A
// rule for one of the secrets, or for what stays readable beside it, wins.
func withDenied(secrets, denied []hiddenPath) []hiddenPath {
	covers := func(p string) bool {
		return slices.ContainsFunc(denied, func(d hiddenPath) bool { return d.path == p || d.dir && within(d.path, p) })
	}
	var out []hiddenPath
	for _, h := range secrets {
		if covers(h.path) {
			continue
		}
		h.shown = slices.DeleteFunc(slices.Clone(h.shown), func(p string) bool {
			real, err := filepath.EvalSymlinks(p)
			return covers(p) || err == nil && covers(real) ||
				slices.ContainsFunc(denied, func(d hiddenPath) bool { return within(p, d.path) })
		})
		out = append(out, h)
	}
	return prune(append(out, denied...))
}

// heldDirs are the directories a command could otherwise rename to get at
// what a rule names by its place, the outermost first: those it can write
// in, less the ones kept read-only, which cannot be renamed either.
func heldDirs(denied []hiddenPath, writable, readOnly []string) []string {
	var out []string
	in := func(dirs []string, p string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return within(d, p) })
	}
	for _, h := range denied {
		for _, d := range h.held {
			if in(writable, d) && !in(readOnly, d) && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	slices.Sort(out)
	return out
}

// keptReadOnly are the directories in roots that the deny globs protect.
func keptReadOnly(globs, roots []string) []string {
	var out []string
	for _, g := range globs {
		if head := literalDenyPrefix(g); head != "" {
			for _, r := range roots {
				d := filepath.Join(r, head)
				if real, err := filepath.EvalSymlinks(d); err == nil {
					out = append(out, d, real)
				}
			}
		}
	}
	return out
}

// closedStandIns are a file and a directory nobody may open, to mount over
// what a deny rule names.
func closedStandIns() (file, dir string, err error) {
	base, err := xdg.StateDir(os.Getenv)
	if err != nil {
		return "", "", err
	}
	base = filepath.Join(base, "sandbox-closed")
	file, dir = filepath.Join(base, "file"), filepath.Join(base, "dir")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Mkdir(dir, 0); err != nil && !os.IsExist(err) {
		return "", "", err
	}
	if f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0); err == nil {
		f.Close()
	} else if !os.IsExist(err) {
		return "", "", err
	}
	return file, dir, errors.Join(os.Chmod(file, 0), os.Chmod(dir, 0))
}

// hiddenPaths are the secrets of this machine that a sandboxed command may
// not read, janetcode's own configuration (it holds API keys) among them.
// One that a write root lies in is left alone: it is what the person asked
// to work on.
func hiddenPaths(roots []string) []hiddenPath {
	var named []string
	var config string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(slices.Clip(roots), home) // a link to it, or above, would hide everything
		for _, s := range secretHomes {
			named = append(named, filepath.Join(home, filepath.FromSlash(s)))
		}
	}
	if dir, err := xdg.ConfigDir(os.Getenv); err == nil && dir != "" {
		config = dir
		named = append(named, dir)
	}
	var out []hiddenPath
	seen := map[string]bool{}
next:
	for _, p := range named {
		real, err := filepath.EvalSymlinks(p)
		if err != nil || seen[real] {
			continue // not there, or there already
		}
		seen[real] = true
		st, err := os.Stat(real)
		if err != nil || st.Mode()&os.ModeDevice != 0 {
			continue // a link to /dev/null says there is no such file
		}
		for _, r := range roots {
			if resolved, err := filepath.EvalSymlinks(r); err == nil {
				r = resolved
			}
			if within(real, r) {
				continue next
			}
		}
		h := hiddenPath{path: real, dir: st.IsDir()}
		if filepath.Base(p) == ".ssh" {
			h.shown = sshPublic(real)
		}
		if skills := filepath.Join(real, "skills"); p == config && isDir(skills) {
			h.shown = append(h.shown, skills)
		}
		out = append(out, h)
	}
	return prune(out)
}

// sshPublic are the files of an ssh directory that hold no key.
func sshPublic(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		// A link counts by what it leads to: settings are often kept elsewhere.
		if st, err := os.Stat(filepath.Join(dir, e.Name())); err != nil || !st.Mode().IsRegular() {
			continue
		}
		if n := e.Name(); n == "config" || strings.HasPrefix(n, "known_hosts") || strings.HasSuffix(n, ".pub") {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// bwrapHidden puts an empty read-only directory over each hidden directory
// and /dev/null over each hidden file.
func bwrapHidden(hidden []hiddenPath) ([]string, error) {
	var args []string
	for _, h := range hidden {
		if h.denied {
			file, dir, err := closedStandIns()
			if err != nil {
				return nil, fmt.Errorf("hiding what a deny rule names: %w", err)
			}
			if h.dir {
				file = dir
			}
			args = append(args, "--ro-bind", file, h.path)
			continue
		}
		if !h.dir {
			// --dev-bind, or opening it is refused where it should read as empty.
			args = append(args, "--dev-bind", "/dev/null", h.path)
			continue
		}
		args = append(args, "--tmpfs", h.path)
		for _, f := range h.shown {
			args = append(args, "--ro-bind", f, f)
		}
		args = append(args, "--remount-ro", h.path)
	}
	return args, nil
}

// seatbeltHidden is the same for sandbox-exec, where a later rule wins.
func seatbeltHidden(hidden []hiddenPath) string {
	var b strings.Builder
	for _, h := range hidden {
		filter := "literal"
		if h.dir {
			filter = "subpath"
		}
		b.WriteString("(deny file-read* file-write* (" + filter + " " + sbString(h.path) + "))\n")
		for _, f := range h.shown {
			b.WriteString("(allow file-read* (subpath " + sbString(f) + "))\n")
			if real, err := filepath.EvalSymlinks(f); err == nil && real != f {
				b.WriteString("(allow file-read* (subpath " + sbString(real) + "))\n")
			}
		}
	}
	return b.String()
}
