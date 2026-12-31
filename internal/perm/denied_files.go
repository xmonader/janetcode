package perm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/shell"
)

// Bounds on looking for denied files, which is done before each sandboxed
// command. Past one nothing runs: leaving a file out quietly would break
// what the rule promises.
const (
	maxDeniedWalk  = 1_000_000
	maxDeniedFiles = 2000
)

// DeniedFiles are the files and directories below root and dirs that a deny
// rule keeps every shell command from reading: rules for bash or for any
// tool with one read: or touches: clause. A sandbox hides them, because a
// script reads a file without its name standing on the command line.
//
// A rule that names a place elsewhere (~/private/**) is followed there,
// except when that is the home directory itself or above it.
func (rs Rules) DeniedFiles(root string, dirs ...string) ([]shell.DeniedPath, error) {
	return rs.deniedFiles(root, dirs, maxDeniedWalk)
}

func (rs Rules) deniedFiles(root string, dirs []string, walkable int) ([]shell.DeniedPath, error) {
	var patterns []string
	for _, r := range rs.Deny {
		if r.Tool != "*" && r.Tool != "bash" {
			continue
		}
		if r = r.compile(); r.paramRule && len(r.params) == 1 && (r.params[0].Name == "read" || r.params[0].Name == "touches") {
			patterns = append(patterns, filepath.ToSlash(expandHome(r.params[0].Pattern)))
		}
	}
	if len(patterns) == 0 {
		return nil, nil
	}
	tops := []string{filepath.Clean(root)}
	add := func(dir string) {
		if !slices.ContainsFunc(tops, func(t string) bool { return !outside(dir, t) }) {
			tops = append(tops, dir)
		}
	}
	for _, d := range dirs {
		add(filepath.Clean(d))
	}
	home, _ := os.UserHomeDir()
	for _, p := range patterns {
		if base := literalBase(p); base != "" && base != "/" && (home == "" || outside(home, base)) {
			add(base)
		}
	}
	var out []shell.DeniedPath
	seen := map[string]bool{}
	for _, top := range tops {
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // what cannot be listed here cannot be there either
			}
			if walkable--; walkable < 0 {
				return errors.New("there are too many files to look through")
			}
			if p == top && d.IsDir() {
				return nil
			}
			i := slices.IndexFunc(patterns, func(pat string) bool { return anyPath(pat, spellings(p, root)) })
			if i < 0 {
				return nil
			}
			real, err := filepath.EvalSymlinks(p)
			if err != nil {
				return nil // a link to nothing
			}
			st, err := os.Stat(real)
			if err != nil || !st.IsDir() && !st.Mode().IsRegular() {
				return nil
			}
			if !seen[real] {
				seen[real] = true
				out = append(out, shell.DeniedPath{Path: real, Dir: st.IsDir(), ByPlace: strings.Contains(strings.TrimPrefix(patterns[i], "**/"), "/")})
			}
			if len(out) > maxDeniedFiles {
				return fmt.Errorf("they match more than %d files; a rule for the directory (%s/**) hides it as one", maxDeniedFiles, filepath.Base(filepath.Dir(p)))
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("the files your deny rules name cannot all be hidden: %w", err)
		}
	}
	return out, nil
}

// literalBase is the directory an absolute pattern starts in, "" for a
// relative one.
func literalBase(pattern string) string {
	if !filepath.IsAbs(filepath.FromSlash(pattern)) {
		return ""
	}
	if i := strings.IndexAny(pattern, "*?"); i >= 0 {
		pattern = pattern[:i]
		pattern = pattern[:strings.LastIndex(pattern, "/")+1]
		return filepath.Clean(filepath.FromSlash(pattern))
	}
	return filepath.Dir(filepath.FromSlash(pattern))
}
