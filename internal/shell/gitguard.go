package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	// maxHookBytes bounds the hooks one snapshot keeps in memory. Of those
	// beyond it only the hash is kept: a change is seen, and not undone.
	maxHookBytes = 8 << 20
	// maxGitFile bounds one file that is kept, maxHashed one that is hashed.
	maxGitFile = 4 << 20
	maxHashed  = 256 << 20
	// maxSample bounds the sample hooks git puts into a new repository.
	maxSample = 64 << 10
	// maxNestedGit bounds submodules within submodules.
	maxNestedGit = 32
	// setAside ends the name of what is moved out of git's sight.
	setAside = "-from-sandbox"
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
	size   int64
	sum    [sha256.Size]byte
	data   []byte // a file's, nil when it was too large to keep
	mode   fs.FileMode
	target string // a link's
}

func (e entry) same(o entry) bool {
	return e.kind == o.kind && e.mode == o.mode && e.target == o.target && e.size == o.size && e.sum == o.sum
}

// kept reports whether the entry can be put back.
func (e entry) kept() bool { return e.kind != fileEntry || e.data != nil || e.size == 0 }

// look reads a path without following a link at its end, and without waiting
// on a pipe.
func look(r *os.Root, name string) entry {
	fi, err := r.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return entry{}
		}
		return entry{kind: oddEntry}
	}
	switch {
	case fi.IsDir():
		return entry{kind: dirEntry}
	case fi.Mode()&fs.ModeSymlink != 0:
		to, _ := r.Readlink(name)
		return entry{kind: linkEntry, target: to}
	case !fi.Mode().IsRegular() || fi.Size() > maxHashed:
		return entry{kind: oddEntry}
	}
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return entry{kind: oddEntry}
	}
	defer f.Close()
	e := entry{kind: fileEntry, mode: fi.Mode().Perm()}
	h := sha256.New()
	if fi.Size() <= maxGitFile {
		data, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
		if err != nil || len(data) > maxGitFile {
			return entry{kind: oddEntry}
		}
		h.Write(data)
		e.data, e.size = data, int64(len(data))
	} else if e.size, err = io.Copy(h, io.LimitReader(f, maxHashed)); err != nil {
		return entry{kind: oddEntry}
	}
	h.Sum(e.sum[:0])
	return e
}

// lookThrough is look for a link, at what it leads to.
func lookThrough(p string) entry {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return entry{}
	}
	r, err := os.OpenRoot(filepath.Dir(real))
	if err != nil {
		return entry{kind: oddEntry}
	}
	defer r.Close()
	return look(r, filepath.Base(real))
}

// moveAside gives name a name git does not look at, and returns that.
func moveAside(r *os.Root, name string) (string, error) {
	to := name + setAside
	for i := 2; ; i++ {
		if _, err := r.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			return to, r.Rename(name, to)
		} else if i > 100 {
			return "", errors.New("there are too many set aside")
		}
		to = fmt.Sprintf("%s%s-%d", name, setAside, i)
	}
}

// openGitDir opens a directory without links in its path. One the command
// closed to its owner is opened again: git can still use what is in it.
func openGitDir(dir string) (*os.Root, error) {
	r, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrPermission) {
		if real, lerr := filepath.EvalSymlinks(dir); lerr == nil && real == dir && os.Chmod(dir, 0o755) == nil {
			return os.OpenRoot(dir)
		}
	}
	return r, err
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
// linked worktree's.
type gitDirSnap struct {
	files    map[string]entry
	through  map[string]entry // what a config that is a link leads to
	hooksDir entry
	hooks    map[string]entry
}

func snapGitDir(r *os.Root, dir string) *gitDirSnap {
	s := &gitDirSnap{files: map[string]entry{}, through: map[string]entry{}, hooks: map[string]entry{}}
	for _, f := range gitDirFiles {
		p := path.Join(dir, f)
		s.files[f] = look(r, p)
		if s.files[f].kind == linkEntry {
			s.through[f] = lookThrough(filepath.Join(r.Name(), filepath.FromSlash(p)))
		}
	}
	hooks := path.Join(dir, "hooks")
	s.hooksDir = look(r, hooks)
	total := 0
	files, _ := filesBelow(r, hooks)
	for _, rel := range files {
		e := look(r, path.Join(hooks, rel))
		if total += len(e.data); total > maxHookBytes {
			e.data = nil
		}
		s.hooks[rel] = e
	}
	return s
}

// filesBelow are the files below a directory that is no link. all is false
// when some of it could not be listed.
func filesBelow(r *os.Root, dir string) (files []string, all bool) {
	if look(r, dir).kind != dirEntry {
		return nil, true
	}
	all = true
	_ = fs.WalkDir(r.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			all = false
		} else if !d.IsDir() {
			files = append(files, strings.TrimPrefix(p, dir+"/"))
		}
		return nil
	})
	return files, all
}

// judge is one Restore under way.
type judge struct {
	top string // the directory commands work in, without links
	// judged are the git directories dealt with, without links. Git is not
	// left to follow anything to one that is not here.
	judged map[string]bool
	// known is what there was before anywhere: hooks and settings that only
	// moved, as git submodule absorbgitdirs moves them, may stay.
	known map[string]bool
}

func knownHook(rel string, e entry) string {
	return "hook\x00" + path.Base(rel) + "\x00" + string(e.sum[:])
}
func knownKey(k string, v []string) string { return "key\x00" + k + "\x00" + strings.Join(v, "\x00") }

func (j *judge) learn(s *gitDirSnap) {
	if s == nil {
		return
	}
	for rel, e := range s.hooks {
		if e.kind == fileEntry {
			j.known[knownHook(rel, e)] = true
		}
	}
	for _, f := range []string{"config", "config.worktree"} {
		e := s.files[f]
		if e.kind == linkEntry {
			e = s.through[f]
		}
		// An ordinary config costs no run of git here.
		if e.kind != fileEntry || e.data == nil {
			continue
		}
		if keys, ok := parseGitConfig(e.data); ok {
			for k, v := range keys {
				if !safeGitKey(k) {
					j.known[knownKey(k, v)] = true
				}
			}
		}
	}
}

// restore deals with the git directory dir below r, and names what it did.
// before is how it was; with nil it was not there, or not known to be a git
// directory. That one may be the person's own, so nothing in it is deleted:
// what git would run is moved aside.
func (j *judge) restore(r *os.Root, dir string, before *gitDirSnap, name func(string) string) []string {
	if look(r, dir).kind != dirEntry && dir != "." {
		return nil // removed with all it held
	}
	real := filepath.Join(r.Name(), filepath.FromSlash(dir))
	j.judged[real] = true
	isNew := before == nil
	if isNew {
		before = &gitDirSnap{}
	}
	var out []string
	undo := func(p string, e entry, why string) {
		if look(r, p).kind != noEntry && (isNew || !e.kept()) {
			to, err := moveAside(r, p)
			if err != nil {
				why += "; it could not be moved: " + err.Error()
			} else {
				why += "; it is now " + path.Base(to)
			}
		}
		if e.kept() {
			if err := put(r, p, e); err != nil {
				why += "; it could not be put back: " + err.Error()
			}
		}
		out = append(out, name(p)+" ("+why+")")
	}
	for _, f := range gitDirFiles {
		p := path.Join(dir, f)
		was, now := before.files[f], look(r, p)
		if was.same(now) {
			if was.kind != linkEntry || f == "commondir" {
				continue
			}
			// The link is as it was; what it leads to may lie in the project.
			was, now = before.through[f], lookThrough(filepath.Join(real, f))
			if was.same(now) {
				continue
			}
			if keep, why := j.config(real, was, now); why != "" {
				if keep.kind != fileEntry {
					keep = entry{}
				}
				undo(p, keep, "in the file it linked to, "+why)
			}
			continue
		}
		if f == "commondir" {
			if was.kind == noEntry && namesItsRepository(dir, now) {
				continue
			}
			undo(p, was, changeOf(was, now))
			continue
		}
		if keep, why := j.config(real, was, now); why != "" {
			undo(p, keep, why)
		}
	}
	j.restoreHooks(r, path.Join(dir, "hooks"), before, isNew, undo)
	return out
}

// namesItsRepository reports a commondir as git worktree add writes it.
func namesItsRepository(dir string, e entry) bool {
	return e.kind == fileEntry && path.Base(path.Dir(dir)) == "worktrees" &&
		path.Join(dir, filepath.ToSlash(strings.TrimSpace(string(e.data)))) == path.Dir(path.Dir(dir))
}

func (j *judge) restoreHooks(r *os.Root, hooks string, before *gitDirSnap, isNew bool, undo func(string, entry, string)) {
	now := look(r, hooks)
	if before.hooksDir.kind == linkEntry {
		if !now.same(before.hooksDir) && now.kind != noEntry {
			undo(hooks, before.hooksDir, "the link was replaced")
		}
		return
	}
	if now.kind != dirEntry && now.kind != noEntry {
		undo(hooks, entry{}, "was replaced by a link or file")
	}
	files, all := filesBelow(r, hooks)
	if !all { // git can run a hook in a directory that cannot be listed
		_ = r.Chmod(hooks, 0o755)
		if files, all = filesBelow(r, hooks); !all {
			if to, err := moveAside(r, hooks); err == nil {
				undo(hooks, entry{}, "it could not be listed, and is now "+path.Base(to))
			} else {
				undo(hooks, entry{}, "it could not be listed")
			}
			files = nil
		}
	}
	seen := map[string]bool{}
	for _, rel := range files {
		seen[rel] = true
		p := path.Join(hooks, rel)
		was, now := before.hooks[rel], look(r, p)
		if was.same(now) {
			continue
		}
		if was.kind == noEntry && now.kind == fileEntry &&
			(strings.HasSuffix(rel, ".sample") && now.size <= maxSample || strings.Contains(rel, setAside) || isNew && j.known[knownHook(rel, now)]) {
			continue
		}
		undo(p, was, changeOf(was, now))
	}
	for rel, was := range before.hooks {
		if !seen[rel] {
			undo(path.Join(hooks, rel), was, "removed")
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
	dirs  map[string]*gitDirSnap
	links map[string]string // where a git directory could be a link instead
}

func snapRepo(dir string) *repoSnap {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	s := &repoSnap{dir: real, dirs: map[string]*gitDirSnap{}}
	r, err := os.OpenRoot(real)
	if err != nil {
		return nil
	}
	defer r.Close()
	var dirs []string
	dirs, s.links = gitDirsIn(r, false)
	for _, d := range dirs {
		s.dirs[d] = snapGitDir(r, d)
	}
	return s
}

// gitOwn are the directories a git directory has of its own.
var gitOwn = []string{"objects", "refs", "logs", "hooks", "info", "lfs", "branches", "rr-cache"}

// gitDirsIn lists the git directories in r: itself, and those below modules
// and worktrees at any depth. links are the links met on the way to one. With
// open, a directory that cannot be listed is opened to its owner.
func gitDirsIn(r *os.Root, open bool) (dirs []string, links map[string]string) {
	dirs, links = []string{"."}, map[string]string{}
	isGit := func(d string) bool { return look(r, path.Join(d, "HEAD")).kind != noEntry }
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := fs.ReadDir(r.FS(), dir)
		if err != nil && open && r.Chmod(dir, 0o755) == nil {
			entries, _ = fs.ReadDir(r.FS(), dir)
		}
		inGit := isGit(dir)
		for _, e := range entries {
			p := path.Join(dir, e.Name())
			if inGit && slices.Contains(gitOwn, e.Name()) {
				continue
			}
			if e.Type()&fs.ModeSymlink != 0 && !inGit {
				links[p], _ = r.Readlink(p)
			}
			if e.IsDir() {
				if isGit(p) || path.Base(dir) == "worktrees" {
					dirs = append(dirs, p)
				}
				walk(p)
			}
		}
	}
	for _, top := range []string{"modules", "worktrees"} {
		switch e := look(r, top); e.kind {
		case linkEntry:
			links[top] = e.target
		case dirEntry:
			walk(top)
		}
	}
	return dirs, links
}

func (s *repoSnap) restore(j *judge) []string {
	if s == nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(s.dir); err != nil || real != s.dir {
		if fi, err := os.Lstat(s.dir); err == nil && fi.Mode()&fs.ModeSymlink != 0 && os.Remove(s.dir) == nil {
			return []string{s.dir + " (was replaced by a link, now removed)"}
		}
		return nil
	}
	if !isDir(s.dir) {
		return nil
	}
	name := func(p string) string { return path.Join(".git", p) }
	r, err := openGitDir(s.dir)
	if err != nil {
		return []string{name("") + " (it cannot be looked at: " + err.Error() + ")"}
	}
	defer r.Close()
	var out []string
	_, links := gitDirsIn(r, true)
	for p, to := range links {
		if before, had := s.links[p]; had && before == to {
			continue
		}
		if r.Remove(p) == nil {
			out = append(out, name(p)+" (a link, removed)")
		}
	}
	dirs, _ := gitDirsIn(r, true)
	for _, d := range dirs {
		out = append(out, j.restore(r, d, s.dirs[d], name)...)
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
	bare    *gitDirSnap          // root itself, which git takes for a repository when it looks like one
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
			if _, err := os.Lstat(filepath.Join(p, ".git")); err != nil {
				g.links[p] = &GitGuard{root: p} // a submodule not checked out
				continue
			}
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
		return fi.Size() > maxHashed || fileContains(p, gitlinkMode)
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

// fileContains looks for what in a file, a piece at a time.
func fileContains(p string, what []byte) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	kept := 0
	for {
		n, err := f.Read(buf[kept:])
		if bytes.Contains(buf[:kept+n], what) {
			return true
		}
		if err != nil {
			return false
		}
		end := kept + n
		kept = min(end, len(what)-1)
		copy(buf, buf[end-kept:end])
	}
}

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
	reverted := g.judge()
	for _, e := range g.extra {
		for _, what := range e.judge() {
			reverted = append(reverted, "in "+e.root+": "+what)
		}
	}
	if len(reverted) == 0 {
		return ""
	}
	sort.Strings(reverted)
	return "[sandbox: put back " + strings.Join(slices.Compact(reverted), "; ") + ". A sandboxed command may not change what git runs later outside the sandbox; if the change was meant, the person can make it with the sandbox off]"
}

func (g *GitGuard) judge() []string {
	j := &judge{top: g.root, judged: map[string]bool{}, known: map[string]bool{}}
	if real, err := filepath.EvalSymlinks(g.root); err == nil {
		j.top = real
	}
	// Only a git directory that is new asks what was known before.
	var learn func(g *GitGuard)
	learn = func(g *GitGuard) {
		for _, s := range g.repos {
			if s != nil {
				for _, d := range s.dirs {
					j.learn(d)
				}
			}
		}
		for _, n := range g.links {
			learn(n)
		}
	}
	if g.mayHoldNew() {
		learn(g)
	}
	return g.restore(j, 0)
}

// mayHoldNew reports whether there is a git directory now that the snapshot
// did not have, or a .git entry of another kind, here or in a submodule.
func (g *GitGuard) mayHoldNew() bool {
	dot := findDotGit(g.root)
	if dot != g.dotGit {
		return true
	}
	if dot == "" {
		return false
	}
	if fi, err := os.Lstat(dot); err != nil || fi.IsDir() != (g.pointer.kind == dirEntry) {
		return true
	}
	for _, s := range g.repos {
		if s == nil {
			return true
		}
		r, err := os.OpenRoot(s.dir)
		if err != nil {
			return true
		}
		dirs, _ := gitDirsIn(r, false)
		r.Close()
		if slices.ContainsFunc(dirs, func(d string) bool { return s.dirs[d] == nil }) {
			return true
		}
	}
	for p, n := range g.links {
		if n.dotGit == "" {
			if _, err := os.Lstat(filepath.Join(p, ".git")); err != nil {
				continue
			}
		}
		if n.mayHoldNew() {
			return true
		}
	}
	gitDir, _ := gitDirsOf(dot)
	return slices.ContainsFunc(gitlinks(g.root, gitDir), func(p string) bool { return g.links[p] == nil })
}

func (g *GitGuard) restore(j *judge, depth int) []string {
	out := g.restorePointer(j)
	for _, s := range g.repos {
		out = append(out, s.restore(j)...)
	}
	own := filepath.Join(g.root, ".git")
	if _, err := os.Lstat(own); err != nil {
		if depth > 0 {
			return out // a submodule not checked out
		}
		if isGitDir(g.root) {
			if r, err := openGitDir(g.root); err == nil {
				out = append(out, j.restore(r, ".", g.bare, func(p string) string { return p })...)
				r.Close()
			}
		}
	} else if own != g.dotGit { // git finds this one before any further up
		out = append(out, j.newDotGit(own)...)
	}
	dot := findDotGit(g.root)
	if dot == "" {
		return out
	}
	gitDir, common := gitDirsOf(dot)
	if gitDir == "" {
		return out
	}
	// Wherever .git leads now, that has been looked at.
	out = append(out, j.follow(gitDir, common)...)
	links := map[string]*GitGuard{}
	maps.Copy(links, g.links)
	for _, p := range gitlinks(g.root, gitDir) {
		if links[p] == nil {
			links[p] = &GitGuard{root: p}
		}
	}
	for p, nested := range links {
		var what []string
		if depth < maxNestedGit {
			what = nested.restore(j, depth+1)
		} else if to, err := asideAt(filepath.Join(p, ".git")); err == nil {
			what = []string{".git (nested too deeply to look at, and is now " + to + ")"}
		}
		for _, w := range what {
			out = append(out, "in "+p+": "+w)
		}
	}
	return out
}

// follow judges the git directories a .git entry leads to, unless that is
// done. One outside where commands work is not theirs to change.
func (j *judge) follow(dirs ...string) []string {
	var out []string
	for _, d := range dirs {
		if j.judged[d] || !within(j.top, d) {
			continue
		}
		s := &repoSnap{dir: d}
		for _, w := range s.restore(j) {
			out = append(out, w+" of "+d)
		}
	}
	return out
}

// newDotGit judges a .git entry that was not there before.
func (j *judge) newDotGit(dot string) []string {
	fi, err := os.Lstat(dot)
	if err != nil {
		return nil
	}
	if fi.IsDir() {
		if real, err := filepath.EvalSymlinks(dot); err == nil {
			return (&repoSnap{dir: real}).restore(j)
		}
		return nil
	}
	if j.mayLead(dot) {
		return nil // to be followed next
	}
	to, err := asideAt(dot)
	if err != nil {
		return []string{".git (added, and it points somewhere else; it could not be moved: " + err.Error() + ")"}
	}
	return []string{".git (added, and it pointed somewhere else; it is now " + to + ")"}
}

// mayLead reports whether a .git file leads to a git directory that has been
// judged or can be. A link may not: git makes none.
func (j *judge) mayLead(dot string) bool {
	if fi, err := os.Lstat(dot); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	gitDir, common := gitDirsOf(dot)
	ok := func(d string) bool { return d != "" && (j.judged[d] || within(j.top, d)) }
	return ok(gitDir) && ok(common)
}

func asideAt(p string) (string, error) {
	r, err := openGitDir(filepath.Dir(p))
	if err != nil {
		return "", err
	}
	defer r.Close()
	return moveAside(r, filepath.Base(p))
}

// restorePointer puts back the .git entry itself, which everything else is
// found through.
func (g *GitGuard) restorePointer(j *judge) []string {
	if g.dotGit == "" {
		return nil
	}
	r, err := openGitDir(filepath.Dir(g.dotGit))
	if err != nil {
		return nil
	}
	defer r.Close()
	now := look(r, ".git")
	switch {
	case now.kind == noEntry || g.pointer.kind == oddEntry:
		return nil
	case g.pointer.kind == dirEntry:
		// git submodule absorbgitdirs leaves a file that leads to where the
		// directory went.
		if now.kind == dirEntry || j.mayLead(g.dotGit) {
			return nil
		}
		if _, err := moveAside(r, ".git"); err != nil {
			return []string{".git (was replaced by a link or file: " + err.Error() + ")"}
		}
		return []string{".git (was replaced by a link or file, now .git" + setAside + "; the repository directory it replaced is gone)"}
	case now.kind == g.pointer.kind && now.target == g.pointer.target && now.sum == g.pointer.sum:
		return nil
	}
	if now.kind == dirEntry {
		_, _ = moveAside(r, ".git")
	}
	if put(r, ".git", g.pointer) != nil {
		return nil
	}
	return []string{".git (it pointed somewhere else)"}
}

// config reports why a config file of the git directory dir may not stand as
// it is now, and what to put in its place: "" when it is unchanged or its
// changes are all to keys a sandboxed command may set. A changed file goes
// back as it was; a new one loses the keys that name programs.
func (j *judge) config(dir string, before, now entry) (keep entry, why string) {
	if now.kind == noEntry {
		if before.kind == noEntry {
			return before, ""
		}
		return before, "it was removed"
	}
	if now.kind != fileEntry || before.kind != noEntry && before.kind != fileEntry || now.data == nil && now.size > 0 {
		return before, changeOf(before, now)
	}
	if before.kind == fileEntry && before.sum == now.sum {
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
		if slices.Equal(a[k], b[k]) || before.kind == noEntry && j.known[knownKey(k, b[k])] {
			continue
		}
		if k == "core.worktree" && !slices.ContainsFunc(b[k], func(v string) bool { return !j.holds(dir, v) }) || safeGitKey(k) {
			continue
		}
		bad = append(bad, k)
	}
	if len(bad) == 0 {
		return now, ""
	}
	sort.Strings(bad)
	why = strings.Join(bad, ", ") + " changed"
	if before.kind == noEntry {
		if data, ok := withoutKeys(now.data, bad); ok {
			e := entry{kind: fileEntry, data: data, size: int64(len(data)), mode: now.mode}
			return e, why
		}
	}
	return before, why
}

// holds reports whether a core.worktree of the git directory dir lies where
// commands work: git checkout writes there, outside the sandbox.
func (j *judge) holds(dir, worktree string) bool {
	p := filepath.FromSlash(worktree)
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	for q := filepath.Clean(p); ; q = filepath.Dir(q) {
		if real, err := filepath.EvalSymlinks(q); err == nil {
			return within(j.top, real) && within(j.top, filepath.Clean(p))
		} else if _, lerr := os.Lstat(q); lerr == nil || q == filepath.Dir(q) {
			return false // a link to nothing yet
		}
	}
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
	"core.symlinks": true, "core.autocrlf": true, "core.eol": true, "core.sparsecheckout": true,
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
