package webui

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/repomap"
	"github.com/xmonader/janetcode/internal/taint"
)

// Which files of a diff sheet start folded because nobody reads them line by
// line. The page folds the very large ones itself; it shows the reason
// either way, so nothing is dropped without saying so.

var lockFiles = map[string]bool{
	"go.sum": true, "go.work.sum": true, "package-lock.json": true, "npm-shrinkwrap.json": true,
	"yarn.lock": true, "pnpm-lock.yaml": true, "bun.lock": true, "bun.lockb": true, "Cargo.lock": true,
	"poetry.lock": true, "uv.lock": true, "Pipfile.lock": true, "Gemfile.lock": true, "composer.lock": true,
}

// generatedMark is Go's header for generated files, also used by other
// tools behind their own comment sign, and the "@generated" tag.
var generatedMark = regexp.MustCompile(`^\s*(//|#|/?\*|--|;)\s*(Code generated .*DO NOT EDIT|.*@generated\b)`)

// generatedHead is how far into a file the mark is looked for.
const generatedHead = 10

// foldReasons is why each file of a git patch starts folded, keyed by its
// place among the "diff --git" headers. top, the repository's directory,
// lets a file's own header be read when the diff does not reach it; "" reads
// nothing.
func foldReasons(top, patch string) map[int]string {
	out := map[int]string{}
	for i, f := range patchBlocks(patch) {
		if why := foldReason(f.name, f.head || top != "" && fileMarked(top, f.name)); why != "" {
			out[i] = why
		}
	}
	return out
}

func foldReason(name string, marked bool) string {
	base := path.Base(name)
	switch {
	case lockFiles[base]:
		return "lock file"
	case strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css"):
		return "minified"
	case taint.DependencyPath(name):
		return "vendored code"
	case strings.Contains("/"+path.Dir(name)+"/", "/dist/"):
		return "build output"
	case marked || repomap.IsGenerated(name):
		return "generated"
	}
	return ""
}

func fileMarked(top, name string) bool {
	p := filepath.Join(top, filepath.FromSlash(name))
	// Lstat: a link or a pipe in the tree is not opened.
	if st, err := os.Lstat(p); err != nil || !st.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 2048))
	lines := strings.SplitN(string(head), "\n", generatedHead+1)
	for _, l := range lines[:min(len(lines), generatedHead)] {
		if generatedMark.MatchString(l) {
			return true
		}
	}
	return false
}

type patchBlock struct {
	name string
	head bool // the diff shows a generated mark at the top of the file
}

// patchBlocks names each file of a git patch and looks for a generated mark
// in the lines of a hunk that starts at the top of it.
func patchBlocks(patch string) []patchBlock {
	var out []patchBlock
	header, left := false, 0
	for l := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(l, "diff --git ") {
			out = append(out, patchBlock{name: gitLineName(l)})
			header, left = true, 0
			continue
		}
		if len(out) == 0 {
			continue
		}
		f := &out[len(out)-1]
		switch {
		case strings.HasPrefix(l, "@@"):
			header, left = false, 0
			if strings.HasPrefix(l, "@@ -1 ") || strings.HasPrefix(l, "@@ -1,") ||
				strings.Contains(l, " +1 @@") || strings.Contains(l, " +1,") {
				left = generatedHead
			}
		case header:
			for _, p := range []string{"rename to ", "copy to ", "--- ", "+++ "} {
				if rest, ok := strings.CutPrefix(l, p); ok {
					name := unquoteGit(rest)
					if p[0] == '-' || p[0] == '+' {
						if name == "/dev/null" || len(name) < 2 {
							continue
						}
						name = name[2:]
					}
					f.name = name
				}
			}
		case left > 0 && l != "":
			left--
			f.head = f.head || generatedMark.MatchString(l[1:])
		}
	}
	return out
}

// gitLineName reads the name off a "diff --git" line, for a file no other
// header names. Both sides are then the same, so an unquoted name with
// spaces splits in the middle.
func gitLineName(l string) string {
	rest := strings.TrimPrefix(l, "diff --git ")
	if strings.HasPrefix(rest, `"`) {
		if q, err := strconv.QuotedPrefix(rest); err == nil {
			return strings.TrimPrefix(unquoteGit(q), "a/")
		}
	}
	if len(rest) < 5 {
		return rest
	}
	return rest[2 : (len(rest)-1)/2]
}

// unquoteGit undoes git's C-style quoting of a name, and the tab it ends a
// name holding a space with.
func unquoteGit(s string) string {
	if u, err := strconv.Unquote(s); err == nil && strings.HasPrefix(s, `"`) {
		return u
	}
	return strings.TrimSuffix(s, "\t")
}
