package prompt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/gitx"
	"github.com/xmonader/janetcode/internal/ignore"
)

// Instructions stops at the working directory, so a session started at
// the repository root never sees web/AGENTS.md. Nested hands such a file
// over when a tool call first touches something under its directory. The
// text joins the conversation: the system prompt is left as it is, which
// keeps the provider's prompt cache.

// vendored are directories whose instruction files are somebody else's.
var vendored = map[string]bool{
	".git": true, "node_modules": true, "vendor": true,
	"third_party": true, "third-party": true, ".venv": true, "venv": true,
}

// Nested hands each instruction file below the working directory's chain
// to the model at most once per session.
type Nested struct {
	// Dir is the session's working directory, read on every call so that
	// /cd is followed.
	Dir func() string

	mu   sync.Mutex
	done map[string]nestedSent // by directory
	used int                   // bytes sent, against maxInstructionTotal
}

// nestedSent is what a directory's file added to the conversation; the
// zero value is one the system prompt already held.
type nestedSent struct {
	text string
	size int
}

// Retain forgets every file whose text the conversation no longer holds,
// with its share of the total, so the next touch sends it again.
func (n *Nested) Retain(held func(text string) bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for d, s := range n.done {
		if s.text == "" || !held(s.text) {
			n.used -= s.size
			delete(n.done, d)
		}
	}
}

// For returns the instruction files these paths bring in and that have not
// been sent (see Retain), outermost first. A relative path is under the working
// directory.
func (n *Nested) For(paths []string) []string {
	cwd, err := filepath.Abs(n.Dir())
	if err != nil || len(paths) == 0 {
		return nil
	}
	root := resolvePath(ProjectRoot(cwd))
	cwd = resolvePath(cwd)

	// The directories from each path up to the first one the system
	// prompt covers: the working directory and everything above it.
	found := map[string]bool{}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		// The deepest directory that exists: the path may be a file, or
		// one about to be written in a directory not yet made.
		for fi, err := os.Stat(p); (err != nil || !fi.IsDir()) && filepath.Dir(p) != p; fi, err = os.Stat(p) {
			p = filepath.Dir(p)
		}
		var chain []string
		for d := resolvePath(p); d != root && within(d, root) && !within(cwd, d); d = filepath.Dir(d) {
			if vendored[filepath.Base(d)] {
				chain = nil // nothing inside it either
				continue
			}
			chain = append(chain, d)
		}
		for _, d := range chain {
			found[d] = true
		}
	}
	if len(found) == 0 {
		return nil
	}
	dirs := make([]string, 0, len(found))
	for d := range found {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs) // a directory sorts before what is inside it

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.done == nil {
		n.done = map[string]nestedSent{}
	}
	// What the system prompt already holds is not sent again (a symlink
	// can name it from below), and counts against the total.
	budget := maxInstructionTotal - n.used
	inPrompt := map[string]bool{}
	for _, in := range Instructions(cwd) {
		inPrompt[resolvePath(in.Path)] = true
		budget -= len(in.Text)
	}
	var out []string
	for _, d := range dirs {
		if _, ok := n.done[d]; ok {
			continue
		}
		left := budget
		in, ok := readInstruction(d, root, &left, func(p string) bool { return mayRead(p, root) })
		if !ok {
			continue
		}
		rel, err := filepath.Rel(root, d)
		if err != nil || inPrompt[resolvePath(in.Path)] {
			n.done[d] = nestedSent{}
			continue
		}
		text := fmt.Sprintf("[project instructions: %s — applies to files under %s/]\n%s",
			in.Name, filepath.ToSlash(rel), strings.TrimSpace(in.Text))
		n.done[d] = nestedSent{text, budget - left}
		n.used += budget - left
		budget = left
		out = append(out, text)
	}
	return out
}

// mayRead reports whether an instruction file below the working directory
// is the project's own: a file that stays inside the root once links are
// followed, and that neither the AI ignore files nor git leave out.
func mayRead(p, root string) bool {
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	real := resolvePath(p)
	if !within(real, root) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, f := range slices.Compact([]string{p, real}) {
		if hit, _ := ignore.For(root).Excluded(f, false); hit {
			return false
		}
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return false
		}
		// Exit 0 means ignored. Outside a repository git fails, and
		// there is nothing to ignore by.
		if _, err := gitx.Run(ctx, root, nil, "-c", "core.fsmonitor=false", "check-ignore", "-q", "--", rel); err == nil {
			return false
		}
	}
	return true
}
