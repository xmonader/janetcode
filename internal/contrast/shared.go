package contrast

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// shared reports that the copy may not be self-contained: the tests could
// load the code from the work tree itself, or from something built from
// it, and then putting the copy's source back changes nothing and every
// test would seem to pass on the old code.
func shared(ctx context.Context, p Plan, root, dir string, run Run) bool {
	roots := []string{root}
	if real, err := filepath.EvalSymlinks(root); err == nil && real != root {
		roots = append(roots, real)
	}
	names := func(data []byte) bool {
		for _, r := range roots {
			if bytes.Contains(data, []byte(r)) {
				return true
			}
		}
		return false
	}
	for _, f := range p.files {
		if names(f.After) {
			return true
		}
	}
	// A link to an absolute path inside the tree leads back out of the copy.
	linked := false
	_ = filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// Stale bytecode matches its source by time and size alone, which
		// a file put back within the same second can satisfy.
		if d.IsDir() && d.Name() == "__pycache__" {
			if err := os.RemoveAll(at); err != nil {
				linked = true
				return filepath.SkipAll
			}
			return filepath.SkipDir
		}
		if d.Name() == "node_modules" || d.Name() == ".venv" || d.Name() == "venv" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if to, err := os.Readlink(at); err == nil && filepath.IsAbs(to) && inside(to, roots) {
				linked = true
				return filepath.SkipAll
			}
		}
		if n := d.Name(); (n == "go.mod" || n == "go.work") && p.Lang == Go {
			if data, err := os.ReadFile(at); err == nil && names(data) {
				linked = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	if linked {
		return true
	}
	switch p.Lang {
	case Python:
		return pythonShared(ctx, p, dir, roots, names, run)
	case JS:
		return jsShared(p, root, roots)
	}
	return false
}

func inside(p string, roots []string) bool {
	for _, r := range roots {
		if rel, err := filepath.Rel(r, p); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// pythonShared asks the interpreter where it imports from: an install of
// the project, editable or not, or a path into the tree, is not the copy.
func pythonShared(ctx context.Context, p Plan, dir string, roots []string, names func([]byte) bool, run Run) bool {
	ok, out := run(ctx, strings.ReplaceAll(p.runner.line(p.runner.python+` -c 'import sys
for p in sys.path: print("path=" + p)'`), roots[0], dir))
	if !ok {
		return true
	}
	seen := false
	for _, l := range strings.Split(out, "\n") {
		d, ok := strings.CutPrefix(strings.TrimSpace(l), "path=")
		if !ok || d == "" {
			continue
		}
		seen = true
		installed := strings.HasSuffix(d, "-packages")
		if !installed && inside(d, roots) {
			return true
		}
		if !installed {
			continue
		}
		var files []string
		for _, pat := range []string{"*.pth", "__editable__*.py", "*.dist-info/direct_url.json", "*.egg-link"} {
			m, _ := filepath.Glob(filepath.Join(d, pat))
			files = append(files, m...)
		}
		for _, f := range files {
			if data, err := os.ReadFile(f); err == nil && names(data) {
				return true
			}
		}
	}
	return !seen
}

var jsFromRe = regexp.MustCompile(`(?:\bfrom\s+|\brequire\(\s*|\bimport\(\s*|\bimport\s+)["']([^"']+)["']`)

// jsShared reports a test that reaches built output or the package by its
// name, and a node_modules entry that links back into the tree, as a
// workspace package does.
func jsShared(p Plan, root string, roots []string) bool {
	var pkg struct {
		Name string `json:"name"`
	}
	dir := filepath.Join(root, filepath.FromSlash(p.runner.dir))
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pkg)
	}
	for _, f := range p.files {
		for _, m := range jsFromRe.FindAllSubmatch(f.After, -1) {
			from := string(m[1])
			if pkg.Name != "" && (from == pkg.Name || strings.HasPrefix(from, pkg.Name+"/")) {
				return true
			}
			for _, part := range strings.Split(path.Clean(from), "/") {
				if part == "dist" || part == "build" || part == "out" {
					return true
				}
			}
		}
	}
	for _, mods := range []string{filepath.Join(root, "node_modules"), filepath.Join(dir, "node_modules")} {
		top, _ := filepath.Glob(filepath.Join(mods, "*"))
		scoped, _ := filepath.Glob(filepath.Join(mods, "@*", "*"))
		for _, at := range append(top, scoped...) {
			to, err := filepath.EvalSymlinks(at)
			if err == nil && inside(to, roots) && !strings.Contains(to, string(filepath.Separator)+"node_modules"+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}
