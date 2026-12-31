package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The workspace profile leaves the project's .git writable, because a
// sandboxed command that cannot commit, check out or fetch is not much
// use. But three things in there run code later, outside any sandbox,
// the next time the person types a git command: a hook, a config key
// that names a program (core.hooksPath, core.fsmonitor, core.sshCommand,
// an alias, a filter or diff driver, include.path, …), and the .git
// entry itself, which a gitdir: line can point at a directory full of
// both. Submodules have their own of each, under .git/modules. So a
// sandboxed command is bracketed: GitGuard records those before it runs
// and puts back whatever it changed afterwards.
//
// Config is judged key by key rather than byte for byte, because some
// ordinary git operations do write it — `git push -u`, `git checkout
// --track`, `git remote add`, `git config user.email`. Changes confined
// to the keys in safeGitKeys stand; any other key changed, added or
// removed puts the whole file back as it was.
//
// It is the enforcement Landlock can have at all (Landlock grants are
// inherited by everything beneath the project root, so it cannot carve
// .git/hooks out), and a backstop for docker and seatbelt, which protect
// .git/hooks with a read-only mount and a deny rule but see only the
// .git directory at the root, not a worktree's gitdir elsewhere, nor a
// config key.

//
// Restore runs outside the sandbox on files the command arranged, so it goes
// through an os.Root opened on each git directory: a link the command left
// there cannot lead it to anything elsewhere.

const (
	// maxHookBytes bounds what one snapshot holds in memory. Hooks are small
	// scripts; a hooks directory beyond this is not snapshotted.
	maxHookBytes = 8 << 20
	// maxGitFile bounds one config or hook file.
	maxGitFile = 4 << 20
	// maxNestedGit bounds submodules within submodules.
	maxNestedGit = 8
)

type entryKind int

const (
	noEntry entryKind = iota
	fileEntry
	linkEntry
	dirEntry
	oddEntry // a pipe, a device, or a file too large to keep
)

// entry is one path as it was: enough to tell a change and to undo it.
type entry struct {
	kind   entryKind
	data   []byte // a file's
	mode   fs.FileMode
	target string // a link's
}

func (e entry) same(o entry) bool {
	return e.kind == o.kind && e.mode == o.mode && e.target == o.target && bytes.Equal(e.data, o.data)
}

// look reads a path without following a link at its end, and without waiting
// on a pipe.
func look(r *os.Root, name string) entry {
	fi, err := r.Lstat(name)
	if err != nil {
		return entry{}
	}
	switch {
	case fi.IsDir():
		return entry{kind: dirEntry}
	case fi.Mode()&fs.ModeSymlink != 0:
		to, _ := r.Readlink(name)
		return entry{kind: linkEntry, target: to}
	case !fi.Mode().IsRegular() || fi.Size() > maxGitFile:
		return entry{kind: oddEntry}
	}
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return entry{kind: oddEntry}
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
	if err != nil || len(data) > maxGitFile {
		return entry{kind: oddEntry}
	}
	return entry{kind: fileEntry, data: data, mode: fi.Mode().Perm()}
}

// put makes name what e says, in place of whatever is there.
func put(r *os.Root, name string, e entry) error {
	if err := r.RemoveAll(name); err != nil {
		return err
	}
	switch e.kind {
	case fileEntry:
		if err := r.MkdirAll(path.Dir(name), 0o755); err != nil {
			return err
		}
		f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, e.mode)
		if err != nil {
			return err
		}
		_, err = f.Write(e.data)
		return errors.Join(err, f.Close(), r.Chmod(name, e.mode))
	case linkEntry:
		return r.Symlink(e.target, name)
	}
	return nil
}

// gitDirFiles lead git to a program, or to another directory's settings.
var gitDirFiles = []string{"config", "config.worktree", "commondir"}

// gitDirSnap is one git directory: the repository's, a submodule's or a
// linked worktree's. The zero value stands for one that was not there.
type gitDirSnap struct {
	files    map[string]entry
	hooksDir entry
	hooks    map[string]entry
	big      bool // the hooks were too many to keep
}

func snapGitDir(r *os.Root, dir string) gitDirSnap {
	s := gitDirSnap{files: map[string]entry{}, hooks: map[string]entry{}}
	for _, f := range gitDirFiles {
		s.files[f] = look(r, path.Join(dir, f))
	}
	s.hooksDir = look(r, path.Join(dir, "hooks"))
	total := 0
	for _, rel := range hookFiles(r, path.Join(dir, "hooks")) {
		e := look(r, path.Join(dir, "hooks", rel))
		if total += len(e.data); total > maxHookBytes {
			s.big = true
			break
		}
		s.hooks[rel] = e
	}
	return s
}

// hookFiles are the files below a hooks directory that is no link.
func hookFiles(r *os.Root, hooks string) []string {
	if fi, err := r.Lstat(hooks); err != nil || !fi.IsDir() {
		return nil
	}
	var out []string
	_ = fs.WalkDir(r.FS(), hooks, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, strings.TrimPrefix(p, hooks+"/"))
		}
		return nil
	})
	return out
}

// restore puts the git directory dir below r back, and names what it did.
func (s gitDirSnap) restore(r *os.Root, dir string, name func(string) string) []string {
	if fi, err := r.Lstat(dir); err != nil || !fi.IsDir() {
		return nil // removed with all it held
	}
	var out []string
	undo := func(p string, e entry, why string) {
		if err := put(r, p, e); err != nil {
			why += "; it could not be put back: " + err.Error()
		}
		out = append(out, name(p)+" ("+why+")")
	}
	for _, f := range gitDirFiles {
		p := path.Join(dir, f)
		before, now := s.files[f], look(r, p)
		if before.same(now) {
			continue
		}
		if f == "commondir" {
			// git worktree add writes one that names the repository itself.
			if before.kind == noEntry && now.kind == fileEntry && path.Dir(dir) == "worktrees" &&
				path.Join(dir, filepath.ToSlash(strings.TrimSpace(string(now.data)))) == "." {
				continue
			}
			undo(p, before, changeOf(before, now))
			continue
		}
		if now.kind == noEntry && before.kind == noEntry {
			continue
		}
		keep, why := judgeConfig(before, now)
		if why != "" {
			undo(p, keep, why)
		}
	}
	s.restoreHooks(r, path.Join(dir, "hooks"), undo)
	return out
}

func (s gitDirSnap) restoreHooks(r *os.Root, hooks string, undo func(string, entry, string)) {
	if s.big {
		return
	}
	if now := look(r, hooks); now.kind != dirEntry && now.kind != noEntry {
		if s.hooksDir.same(now) {
			return
		}
		undo(hooks, entry{}, "was replaced by a link or file")
	}
	if s.hooksDir.kind == linkEntry {
		if now := look(r, hooks); !now.same(s.hooksDir) {
			undo(hooks, s.hooksDir, "the link was replaced")
		}
		return
	}
	seen := map[string]bool{}
	for _, rel := range hookFiles(r, hooks) {
		seen[rel] = true
		p := path.Join(hooks, rel)
		before, now := s.hooks[rel], look(r, p)
		if before.same(now) || before.kind == noEntry && now.kind == fileEntry && strings.HasSuffix(rel, ".sample") {
			continue
		}
		undo(p, before, changeOf(before, now))
	}
	for rel, before := range s.hooks {
		if !seen[rel] {
			undo(path.Join(hooks, rel), before, "removed")
		}
	}
}

func changeOf(before, now entry) string {
	switch {
	case before.kind == noEntry:
		return "added"
	case now.kind == noEntry:
		return "removed"
	}
	return "changed"
}

// repoSnap is a repository's git directory with those of its submodules and
// linked worktrees, by their path below it.
type repoSnap struct {
	dir   string // without links
	dirs  map[string]gitDirSnap
	links map[string]string // where a git directory could be a link instead
}

func snapRepo(dir string) *repoSnap {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	s := &repoSnap{dir: real, dirs: map[string]gitDirSnap{}}
	r, err := os.OpenRoot(real)
	if err != nil {
		return nil
	}
	defer r.Close()
	var dirs []string
	dirs, s.links = gitDirsIn(r)
	for _, d := range dirs {
		s.dirs[d] = snapGitDir(r, d)
	}
	return s
}

// gitDirsIn lists the git directories in r: itself, and those below modules
// and worktrees at any depth. links are the links met on the way to one.
func gitDirsIn(r *os.Root) (dirs []string, links map[string]string) {
	dirs, links = []string{"."}, map[string]string{}
	isGit := func(d string) bool { _, err := r.Lstat(path.Join(d, "HEAD")); return err == nil }
	for _, top := range []string{"modules", "worktrees"} {
		e := look(r, top)
		if e.kind == linkEntry {
			links[top] = e.target
		}
		if e.kind != dirEntry {
			continue
		}
		_ = fs.WalkDir(r.FS(), top, func(p string, d fs.DirEntry, err error) error {
			if err != nil || p == top {
				return nil
			}
			parent := path.Dir(p)
			inGit := parent != top && isGit(parent)
			if inGit && d.Name() != "modules" && d.Name() != "worktrees" {
				if d.IsDir() {
					return fs.SkipDir // a git directory's own: objects, refs, hooks
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				links[p], _ = r.Readlink(p)
			}
			if d.IsDir() && (isGit(p) || path.Base(parent) == "worktrees") {
				dirs = append(dirs, p)
			}
			return nil
		})
	}
	return dirs, links
}

func (s *repoSnap) restore() []string {
	if s == nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(s.dir); err != nil || real != s.dir {
		if fi, err := os.Lstat(s.dir); err == nil && fi.Mode()&fs.ModeSymlink != 0 && os.Remove(s.dir) == nil {
			return []string{s.dir + " (was replaced by a link, now removed)"}
		}
		return nil
	}
	r, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil
	}
	defer r.Close()
	name := func(p string) string { return path.Join(".git", p) }
	var out []string
	_, links := gitDirsIn(r)
	for p, to := range links {
		if before, had := s.links[p]; had && before == to {
			continue
		}
		if r.Remove(p) == nil {
			out = append(out, name(p)+" (a link, removed)")
		}
	}
	dirs, _ := gitDirsIn(r)
	for _, d := range dirs {
		out = append(out, s.dirs[d].restore(r, d, name)...)
	}
	return out
}

// GitGuard is one command's before-picture of the parts of a repository
// that run code later.
type GitGuard struct {
	root    string // where the command ran
	dotGit  string // the .git entry of the work tree root lies in, "" for none
	pointer entry  // what that entry was: a directory, a file or a link
	repos   []*repoSnap
	bare    gitDirSnap           // root itself, which git takes for a repository when it looks like one
	links   map[string]*GitGuard // the repositories the index names as submodules
	extra   []*GitGuard          // the other directories the command may write
}

// SnapshotGit records the repository root sits in, or that it sits in none:
// one the command makes is judged when it ends. The same goes for each of
// extra, the directories granted beside it. Restore on nil does nothing.
func SnapshotGit(root string, extra ...string) *GitGuard {
	g := snapshotGit(root, 0)
	for _, d := range extra {
		g.extra = append(g.extra, snapshotGit(d, 0))
	}
	return g
}

func snapshotGit(root string, depth int) *GitGuard {
	g := &GitGuard{root: filepath.Clean(root), links: map[string]*GitGuard{}}
	if r, err := os.OpenRoot(g.root); err == nil {
		g.bare = snapGitDir(r, ".")
		r.Close()
	}
	g.dotGit = findDotGit(g.root)
	if g.dotGit == "" {
		return g
	}
	if r, err := os.OpenRoot(filepath.Dir(g.dotGit)); err == nil {
		g.pointer = look(r, ".git")
		r.Close()
	}
	gitDir, common := gitDirsOf(g.dotGit)
	if gitDir == "" {
		return g
	}
	g.repos = append(g.repos, snapRepo(common))
	if !within(common, gitDir) {
		g.repos = append(g.repos, snapRepo(gitDir))
	}
	if depth < maxNestedGit {
		for _, p := range gitlinks(g.root, gitDir) {
			g.links[p] = snapshotGit(p, depth+1)
		}
	}
	return g
}

// gitDirsOf follows a .git entry to its git directory and to the common one,
// both without links; "" when it leads nowhere.
func gitDirsOf(dotGit string) (gitDir, common string) {
	gitDir = dotGit
	if fi, err := os.Stat(dotGit); err != nil {
		return "", ""
	} else if fi.Mode().IsRegular() && fi.Size() < maxGitFile {
		data, err := os.ReadFile(dotGit)
		if err != nil {
			return "", ""
		}
		line, _, _ := strings.Cut(string(data), "\n")
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
		if !ok {
			return "", ""
		}
		if gitDir = filepath.FromSlash(strings.TrimSpace(p)); !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(filepath.Dir(dotGit), gitDir)
		}
	} else if !fi.IsDir() {
		return "", ""
	}
	gitDir, err := filepath.EvalSymlinks(gitDir)
	if err != nil {
		return "", ""
	}
	common = gitDir
	if r, err := os.OpenRoot(gitDir); err == nil {
		if e := look(r, "commondir"); e.kind == fileEntry {
			c := filepath.FromSlash(strings.TrimSpace(string(e.data)))
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitDir, c)
			}
			if c, err := filepath.EvalSymlinks(c); err == nil {
				common = c
			}
		}
		r.Close()
	}
	return gitDir, common
}

// gitlinkMode is how the index stores the mode of a submodule, 160000. Any
// repository added with git add gets it, and git status in the outer one
// then runs in the inner one, under its settings.
var gitlinkMode = []byte{0, 0, 0xe0, 0}

// gitlinks are the directories below root that the index names as submodules.
func gitlinks(root, gitDir string) []string {
	indexes, _ := filepath.Glob(filepath.Join(gitDir, "sharedindex.*"))
	if !slices.ContainsFunc(append(indexes, filepath.Join(gitDir, "index")), func(p string) bool {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
		data, err := os.ReadFile(p)
		return err == nil && bytes.Contains(data, gitlinkMode)
	}) {
		return nil
	}
	out, err := plainGit(root, nil, "-c", "core.fsmonitor=false", "--no-optional-locks", "ls-files", "-s", "-z")
	if err != nil {
		return nil
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, line := range strings.Split(string(out), "\x00") {
		meta, name, _ := strings.Cut(line, "\t")
		if !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		p := filepath.Join(realRoot, filepath.FromSlash(name))
		if real, err := filepath.EvalSymlinks(p); err == nil && real == p && !slices.Contains(dirs, p) {
			dirs = append(dirs, p) // git itself does not go through a link
		}
	}
	return dirs
}

// topDir is where git runs when it is given a file: a command can make a
// repository in the temp dir, and not here.
const topDir = string(filepath.Separator)

// plainGit runs a git command that only reads what it is given.
func plainGit(dir string, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, ScrubEnv(os.Environ()), bytes.NewReader(stdin)
	return cmd.Output()
}

// isGitDir reports whether git would take dir itself for a repository.
func isGitDir(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) && isDir(filepath.Join(dir, "objects")) && isDir(filepath.Join(dir, "refs"))
}

// findDotGit walks up from dir to the .git entry of the work tree it is
// in, "" when there is none.
func findDotGit(dir string) string {
	dir = filepath.Clean(dir)
	for {
		p := filepath.Join(dir, ".git")
		if _, err := os.Lstat(p); err == nil {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Restore puts back what the command changed and returns a note for the
// command's output, "" when it changed nothing guarded.
func (g *GitGuard) Restore() string {
	if g == nil {
		return ""
	}
	reverted := g.restore(0)
	for _, e := range g.extra {
		for _, what := range e.restore(0) {
			reverted = append(reverted, "in "+e.root+": "+what)
		}
	}
	if len(reverted) == 0 {
		return ""
	}
	sort.Strings(reverted)
	return "[sandbox: put back " + strings.Join(slices.Compact(reverted), "; ") + ". A sandboxed command may not change what git runs later outside the sandbox; if the change was meant, the person can make it with the sandbox off]"
}

func (g *GitGuard) restore(depth int) []string {
	out := g.restorePointer()
	for _, s := range g.repos {
		out = append(out, s.restore()...)
	}
	own := filepath.Join(g.root, ".git")
	if fi, err := os.Lstat(own); err != nil {
		if r, err := os.OpenRoot(g.root); err == nil {
			if isGitDir(g.root) {
				out = append(out, g.bare.restore(r, ".", func(p string) string { return p })...)
			}
			r.Close()
		}
	} else if own != g.dotGit { // git finds this one before any further up
		if fi.IsDir() {
			made := &repoSnap{dir: own}
			if real, err := filepath.EvalSymlinks(own); err == nil {
				made.dir = real
			}
			out = append(out, made.restore()...)
		} else if os.Remove(own) == nil {
			out = append(out, ".git (added, and it pointed somewhere else)")
		}
	}
	if depth >= maxNestedGit {
		return out
	}
	links := maps.Clone(g.links)
	if dot := findDotGit(g.root); dot != "" {
		if gitDir, _ := gitDirsOf(dot); gitDir != "" {
			for _, p := range gitlinks(g.root, gitDir) {
				if _, had := links[p]; !had {
					links[p] = nil
				}
			}
		}
	}
	for p, nested := range links {
		what := []string(nil)
		if nested != nil {
			what = nested.restore(depth + 1)
		} else {
			what = g.judgeNewLink(p)
		}
		for _, w := range what {
			out = append(out, "in "+p+": "+w)
		}
	}
	return out
}

// judgeNewLink looks at a repository the command added to the index. It may
// be one the person had there before, so nothing of it is lost: a config that
// names programs is kept beside the one without them.
func (g *GitGuard) judgeNewLink(p string) []string {
	dot := filepath.Join(p, ".git")
	if fi, err := os.Lstat(dot); err != nil {
		return nil
	} else if !fi.IsDir() {
		// What git submodule add writes leads to a directory judged already.
		if gitDir, _ := gitDirsOf(dot); gitDir != "" && slices.ContainsFunc(g.repos, func(s *repoSnap) bool { return s != nil && within(s.dir, gitDir) }) {
			return nil
		}
		if os.Rename(dot, dot+"-from-sandbox") != nil {
			return nil
		}
		return []string{".git (it pointed somewhere else, and is now .git-from-sandbox)"}
	}
	r, err := os.OpenRoot(dot)
	if err != nil {
		return nil
	}
	defer r.Close()
	var out []string
	for _, f := range gitDirFiles {
		now := look(r, f)
		keep, why := entry{}, "added"
		if now.kind == noEntry {
			continue
		}
		if f != "commondir" {
			keep, why = judgeConfig(entry{}, now)
		}
		if why == "" || r.Rename(f, f+"-from-sandbox") != nil {
			continue
		}
		_ = put(r, f, keep)
		out = append(out, ".git/"+f+" ("+why+"; as it was in "+f+"-from-sandbox)")
	}
	return out
}

// restorePointer puts back the .git entry itself, which everything else is
// found through.
func (g *GitGuard) restorePointer() []string {
	if g.dotGit == "" {
		return nil
	}
	r, err := os.OpenRoot(filepath.Dir(g.dotGit))
	if err != nil {
		return nil
	}
	defer r.Close()
	now := look(r, ".git")
	switch {
	case now.kind == noEntry || g.pointer.kind == oddEntry:
		return nil
	case g.pointer.kind == dirEntry:
		if now.kind == dirEntry {
			return nil
		}
		// The directory itself is gone and cannot be conjured back, so what
		// git would follow is removed and the note says so.
		_ = r.Remove(".git")
		return []string{".git (was replaced by a link or file, now removed; the repository directory it replaced is gone)"}
	case now.kind == g.pointer.kind && now.target == g.pointer.target && bytes.Equal(now.data, g.pointer.data):
		return nil
	}
	if put(r, ".git", g.pointer) != nil {
		return nil
	}
	return []string{".git (it pointed somewhere else)"}
}

// judgeConfig reports why a config file may not stand as it is now, and what
// to put in its place: "" when it is unchanged or its changes are all to keys
// a sandboxed command may set. A changed file goes back as it was; a new one
// loses the keys that name programs.
func judgeConfig(before, now entry) (keep entry, why string) {
	if now.kind == noEntry {
		return before, "it was removed"
	}
	if now.kind != fileEntry || before.kind != noEntry && before.kind != fileEntry {
		return before, changeOf(before, now)
	}
	if bytes.Equal(before.data, now.data) {
		return before, "" // only its mode
	}
	a, okA := parseGitConfig(before.data)
	b, okB := parseGitConfig(now.data)
	if !okA || !okB {
		return before, "it no longer parses as a git config"
	}
	keys := maps.Clone(a)
	maps.Copy(keys, b)
	var bad []string
	for k := range keys {
		if !slices.Equal(a[k], b[k]) && !safeGitKey(k) {
			bad = append(bad, k)
		}
	}
	if len(bad) == 0 {
		return now, ""
	}
	sort.Strings(bad)
	why = strings.Join(bad, ", ") + " changed"
	if before.kind == noEntry {
		if data, ok := withoutKeys(now.data, bad); ok {
			return entry{kind: fileEntry, data: data, mode: now.mode}, why
		}
	}
	return before, why
}

// withoutKeys is a config file with keys taken out of it.
func withoutKeys(data []byte, keys []string) ([]byte, bool) {
	dir, err := os.MkdirTemp("", "janetcode-gitconfig-")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "config")
	if os.WriteFile(f, data, 0o600) != nil {
		return nil, false
	}
	for _, k := range keys {
		if _, err := plainGit(topDir, nil, "config", "--file", f, "--unset-all", k); err != nil {
			return nil, false
		}
	}
	data, err = os.ReadFile(f)
	if err != nil {
		return nil, false
	}
	left, ok := parseGitConfig(data)
	return data, ok && !slices.ContainsFunc(keys, func(k string) bool { return left[k] != nil })
}

// safeGitKeys are the config keys ordinary git operations write and that
// name no program: tracking (push -u, checkout --track), remotes (remote
// add, set-url), identity, and a few plain preferences. A "*" stands for
// a subsection name (a branch or remote).
var safeGitKeys = map[string]bool{
	"branch.*.remote": true, "branch.*.merge": true, "branch.*.rebase": true,
	"branch.*.pushremote": true, "branch.*.description": true,
	"remote.*.url": true, "remote.*.pushurl": true, "remote.*.fetch": true,
	"remote.*.push": true, "remote.*.tagopt": true, "remote.*.prune": true,
	"remote.*.mirror": true, "remote.*.skipfetchall": true, "remote.*.promisor": true,
	"remote.*.partialclonefilter": true,
	"submodule.*.url":             true, "submodule.*.active": true, "submodule.*.branch": true,
	"user.name": true, "user.email": true,
	"core.repositoryformatversion": true, "core.filemode": true, "core.bare": true,
	"core.logallrefupdates": true, "core.ignorecase": true, "core.precomposeunicode": true,
	"core.symlinks": true, "core.worktree": true, "core.autocrlf": true, "core.eol": true, "core.sparsecheckout": true,
	"extensions.worktreeconfig": true, "extensions.objectformat": true, "extensions.refstorage": true,
	"extensions.partialclone": true, "extensions.relativeworktrees": true, "core.sparsecheckoutcone": true,
	"init.defaultbranch": true, "pull.rebase": true, "pull.ff": true,
	"push.default": true, "push.autosetupremote": true, "fetch.prune": true,
	"rerere.enabled": true, "gc.auto": true, "index.version": true,
}

func safeGitKey(k string) bool {
	if safeGitKeys[k] {
		return true
	}
	parts := strings.Split(k, ".")
	if len(parts) >= 3 {
		return safeGitKeys[parts[0]+".*."+parts[len(parts)-1]]
	}
	if len(parts) == 2 && (parts[0] == "advice" || parts[0] == "color") {
		return true
	}
	return false
}

// parseGitConfig reads a config file into key and values, as git does: it is
// git that reads it, so that nothing it would obey is missed. Includes are not
// followed, and are keys like any other. ok is false when git cannot read it.
func parseGitConfig(data []byte) (map[string][]string, bool) {
	out := map[string][]string{}
	if len(bytes.TrimSpace(data)) == 0 {
		return out, true
	}
	list, err := plainGit(topDir, data, "config", "--file", "-", "--list", "-z")
	if err != nil {
		return nil, false
	}
	for _, item := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		k, v, has := strings.Cut(item, "\n")
		if !has {
			v = "true"
		}
		if k != "" {
			out[k] = append(out[k], v)
		}
	}
	return out, true
}

// String is for debugging and tests.
func (g *GitGuard) String() string {
	if g == nil || g.dotGit == "" {
		return "<no repository>"
	}
	return fmt.Sprintf("guard %s: %d repositories", g.dotGit, len(g.repos)+len(g.links))
}
