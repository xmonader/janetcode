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
	maxDeniedFiles = 500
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
	d := deniedWalk{patterns: patterns, root: root, seen: map[string]bool{}, left: walkable}
	for _, dir := range append([]string{root}, dirs...) {
		dir = filepath.Clean(dir)
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue // granted and gone since
		}
		d.tops = append(d.tops, walkTop{dir, real})
	}
	places := slices.Clone(d.tops)
	home, _ := os.UserHomeDir()
	for _, p := range patterns {
		base := literalBase(p)
		if base == "" {
			continue
		}
		if !strings.ContainsAny(p, "*?") {
			d.consider(filepath.FromSlash(p), p)
			continue
		}
		real, err := filepath.EvalSymlinks(base)
		if err != nil || base == "/" || home != "" && !outside(home, base) {
			continue
		}
		if !slices.ContainsFunc(places, func(t walkTop) bool { return !outside(real, t.real) }) {
			places = append(places, walkTop{base, real})
		}
	}
	for _, top := range places {
		if err := d.walk(top); err != nil {
			return nil, fmt.Errorf("the files your deny rules name cannot all be hidden: %w", err)
		}
	}
	return d.out, nil
}

// walkTop is a directory to look through, as it is named and without links.
type walkTop struct{ named, real string }

type deniedWalk struct {
	patterns []string
	root     string
	tops     []walkTop // where commands work, which is never hidden itself
	seen     map[string]bool
	left     int
	out      []shell.DeniedPath
}

func (d *deniedWalk) walk(top walkTop) error {
	return filepath.WalkDir(top.real, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			// A directory that cannot be listed may hold what a rule names,
			// and the command could open it up: it is hidden as a whole.
			if e != nil && e.IsDir() && !errors.Is(err, fs.ErrNotExist) {
				d.hide(p, true, "")
			}
			return nil
		}
		if d.left--; d.left < 0 {
			return errors.New("there are too many files to look through")
		}
		if p == top.real && slices.Contains(d.tops, top) {
			return nil
		}
		names := spellings(p, d.root)
		if top.named != top.real {
			names = append(names, spellings(top.named+strings.TrimPrefix(p, top.real), d.root)...)
		}
		i := slices.IndexFunc(d.patterns, func(pat string) bool { return anyPath(pat, names) })
		if i < 0 {
			return nil
		}
		hidden := d.consider(p, d.patterns[i])
		if len(d.out) > maxDeniedFiles {
			return fmt.Errorf("they match more than %d files; a rule for a directory (dir/**) hides it as one", maxDeniedFiles)
		}
		if hidden && e.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
}

// consider hides what the path p leads to, which pattern names.
func (d *deniedWalk) consider(p, pattern string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err == nil {
		st, serr := os.Stat(real)
		if serr == nil && (st.IsDir() || st.Mode().IsRegular()) {
			return d.hide(real, st.IsDir(), pattern)
		}
		err = serr
	}
	if errors.Is(err, fs.ErrPermission) {
		if real, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			d.hide(real, true, pattern) // it can be listed and not entered
		}
	}
	return false
}

// hide adds one path, unless a command has to work in it.
func (d *deniedWalk) hide(real string, dir bool, pattern string) bool {
	if dir && slices.ContainsFunc(d.tops, func(t walkTop) bool { return !outside(t.real, real) }) {
		return false
	}
	if !d.seen[real] {
		d.seen[real] = true
		d.out = append(d.out, shell.DeniedPath{Path: real, Dir: dir, ByPlace: strings.Contains(strings.TrimPrefix(pattern, "**/"), "/")})
	}
	return true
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
