package shell

import (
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
	// What lies in a hidden directory is hidden with it, and nothing can be
	// mounted there any more.
	return slices.DeleteFunc(slices.Clone(out), func(h hiddenPath) bool {
		return slices.ContainsFunc(out, func(o hiddenPath) bool { return o.dir && o.path != h.path && within(o.path, h.path) })
	})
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
func bwrapHidden(hidden []hiddenPath) []string {
	var args []string
	for _, h := range hidden {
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
	return args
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
