// Package aiwatch reads the comments the user writes to the model in
// their own editor: "// make this retry AI!" asks for a change and
// "# why is this global? AI?" asks a question.
//
// Only comments that appear or change while the watch runs count. What
// was there when it started, what a commit, checkout or stash brings in,
// and what the agent itself writes are taken as the starting point.
package aiwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

const (
	// maxFile is the largest file read for comments.
	maxFile = 1 << 20
	// bulk is how many files may change between two polls and still be
	// read as the user's saves. More is a branch switch, a stash, a
	// code generator or a formatter run over the tree.
	bulk = 10
	// maxFiles bounds the changed files looked at.
	maxFiles = 2000

	gitTimeout = 10 * time.Second
)

// Comment is one AI comment found in a file.
type Comment struct {
	Path string // relative to the watched root, slash separated
	Line int
	Mark byte // '!', '?', or 0 for context
	Text []string
	key  string
}

// Result is what one poll found.
type Result struct {
	// Requests are the new AI! and AI? comments. Context are the AI
	// comments without a mark gathered since the last request.
	Requests, Context []Comment
	// Note says why comments were taken as already there.
	Note string
}

type file struct {
	size  int64
	mtime time.Time
	marks []marker
}

// agentText is what one tool call of the agent was given to write.
type agentText struct {
	text string
	done time.Time // zero while the call runs
}

// Watcher watches one directory of a git work tree.
type Watcher struct {
	root string

	mu    sync.Mutex
	refs  string // HEAD and the stash, as last seen
	files map[string]*file
	held  []Comment // context comments waiting for a request
	agent []*agentText
}

// Root is the directory watched.
func (w *Watcher) Root() string { return w.root }

// New takes the starting point of root, which must be in a git work
// tree: git says which files are the user's and which are ignored, and
// what a file held before it was touched.
func New(root string) (*Watcher, error) {
	w := &Watcher{root: root}
	if _, err := w.git("rev-parse", "--show-toplevel"); err != nil {
		return nil, errors.New("watching for AI comments needs a git repository")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w, w.baseline()
}

// Rebaseline takes the files as they are now as the starting point, for
// a change the harness made itself (/undo, /diff revert).
func (w *Watcher) Rebaseline() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.baseline()
}

func (w *Watcher) baseline() error {
	w.files, w.held = map[string]*file{}, nil
	w.refs = w.readRefs()
	dirty, err := w.dirty()
	if err != nil {
		return err
	}
	for _, p := range dirty {
		if f, ok := w.read(p); ok {
			w.files[p] = f
		}
	}
	return nil
}

// AgentCall records the input of a tool call about to run, so that a
// comment the agent writes is not read back as the user's. The returned
// function marks the call as finished.
func (w *Watcher) AgentCall(input []byte) func() {
	var v any
	if json.Unmarshal(input, &v) != nil {
		return func() {}
	}
	var sb strings.Builder
	written(&sb, v)
	a := &agentText{text: sb.String()}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.agent = append(w.agent, a)
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		a.done = time.Now()
	}
}

// written collects the strings of a tool input, leaving out the text an
// edit replaces: that is what the agent takes away, not what it writes.
func written(sb *strings.Builder, v any) {
	switch v := v.(type) {
	case string:
		sb.WriteString(v)
		sb.WriteByte('\n')
	case []any:
		for _, x := range v {
			written(sb, x)
		}
	case map[string]any:
		for k, x := range v {
			if !strings.HasPrefix(k, "old") {
				written(sb, x)
			}
		}
	}
}

func (w *Watcher) byAgent(raw string) bool {
	return slices.ContainsFunc(w.agent, func(a *agentText) bool { return strings.Contains(a.text, raw) })
}

// Poll looks at the files changed since the last call.
func (w *Watcher) Poll() Result {
	w.mu.Lock()
	defer w.mu.Unlock()
	start := time.Now()
	running := slices.ContainsFunc(w.agent, func(a *agentText) bool { return a.done.IsZero() })
	// A call's text is kept for one poll after it ends, and for as long
	// as another call still runs: a subagent's edits reach the tree when
	// the task call that started it applies them.
	defer func() {
		if !running {
			w.agent = slices.DeleteFunc(w.agent, func(a *agentText) bool {
				return !a.done.IsZero() && a.done.Before(start)
			})
		}
	}()

	if refs := w.readRefs(); refs != w.refs {
		had := len(w.held) > 0
		_ = w.baseline()
		if had || w.anyMarks() {
			return Result{Note: "HEAD or the stash changed: the AI comments now in the files are not sent"}
		}
		return Result{}
	}
	paths, err := w.dirty()
	if err != nil {
		return Result{}
	}
	for p := range w.files {
		if !slices.Contains(paths, p) {
			paths = append(paths, p) // reverted or committed: see what it holds now
		}
	}
	slices.Sort(paths)

	var found []Comment
	changed := 0
	for _, p := range paths {
		old := w.files[p]
		info, err := os.Lstat(filepath.Join(w.root, filepath.FromSlash(p)))
		if err != nil {
			delete(w.files, p)
			continue
		}
		if old != nil && old.size == info.Size() && old.mtime.Equal(info.ModTime()) {
			continue
		}
		f, ok := w.read(p)
		if !ok {
			continue
		}
		changed++
		w.files[p] = f
		if len(f.marks) == 0 {
			continue
		}
		seen := map[string]int{}
		if old != nil {
			seen = count(old.marks)
		}
		var head map[string]int
		now := map[string]int{}
		for _, m := range f.marks {
			k := m.key()
			if now[k]++; now[k] <= seen[k] {
				continue
			}
			// What the committed file already holds was not written now:
			// it is new to us, or a revert brought it back.
			if head == nil {
				head = w.headMarks(p)
			}
			if now[k] <= head[k] {
				continue
			}
			if w.byAgent(m.raw) {
				continue
			}
			found = append(found, Comment{Path: p, Line: m.line, Mark: m.mark, Text: m.text, key: k})
		}
	}
	if changed > bulk && len(found) > 0 {
		return Result{Note: fmt.Sprintf("%d files changed at once: their AI comments are taken as already there; save one again (edit its text) to send it", changed)}
	}

	var res Result
	for _, c := range found {
		if c.Mark == 0 {
			w.held = append(w.held, c)
		} else {
			res.Requests = append(res.Requests, c)
		}
	}
	if len(res.Requests) == 0 {
		return res
	}
	for _, c := range w.held {
		// Only context that is still in its file, at its line now.
		if f := w.files[c.Path]; f != nil {
			if i := slices.IndexFunc(f.marks, func(m marker) bool { return m.key() == c.key }); i >= 0 {
				c.Line, c.Text = f.marks[i].line, f.marks[i].text
				res.Context = append(res.Context, c)
			}
		}
	}
	w.held = nil
	return res
}

func (w *Watcher) anyMarks() bool {
	for _, f := range w.files {
		if len(f.marks) > 0 {
			return true
		}
	}
	return false
}

func count(ms []marker) map[string]int {
	n := map[string]int{}
	for _, m := range ms {
		n[m.key()]++
	}
	return n
}

// read is the file's markers, or false when it is not one that is read.
func (w *Watcher) read(p string) (*file, bool) {
	s := syntaxFor(p)
	if s == nil {
		return nil, false
	}
	abs := filepath.Join(w.root, filepath.FromSlash(p))
	info, err := os.Lstat(abs)
	// A link may point out of the project.
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, false
	}
	if out, _ := ignore.For(w.root).Excluded(abs, false); out {
		return nil, false
	}
	data, err := os.ReadFile(abs)
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		return nil, false
	}
	return &file{size: info.Size(), mtime: info.ModTime(), marks: markers(s, string(data))}, true
}

// headMarks counts the markers the committed version of p holds.
func (w *Watcher) headMarks(p string) map[string]int {
	out, err := w.git("show", "HEAD:./"+p)
	if s := syntaxFor(p); err == nil && s != nil {
		return count(markers(s, out))
	}
	return map[string]int{}
}

func (w *Watcher) readRefs() string {
	head, _ := w.git("rev-parse", "-q", "--verify", "HEAD")
	stash, _ := w.git("rev-parse", "-q", "--verify", "refs/stash")
	branch, _ := w.git("symbolic-ref", "-q", "HEAD")
	return head + stash + branch
}

// dirty is the files under root git reports as changed or untracked;
// ignored files are never among them.
func (w *Watcher) dirty() ([]string, error) {
	prefix, err := w.git("rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	prefix = strings.TrimSpace(prefix)
	out, err := w.git("status", "--porcelain", "-z", "--untracked-files=all", "--", ".")
	if err != nil {
		return nil, err
	}
	var paths []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries) && len(paths) < maxFiles; i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		if e[0] == 'R' || e[0] == 'C' || e[1] == 'R' || e[1] == 'C' {
			i++ // the name it had follows
		}
		if p, ok := strings.CutPrefix(e[3:], prefix); ok && syntaxFor(p) != nil {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

func (w *Watcher) git(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	// git status would otherwise take index.lock every second and fail a
	// commit the user makes meanwhile.
	out, err := gitx.RunBytes(ctx, w.root, []string{"GIT_OPTIONAL_LOCKS=0"}, args...)
	return string(out), err
}
