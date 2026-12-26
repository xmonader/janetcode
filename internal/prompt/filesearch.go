package prompt

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/ignore"
)

// An @mention also finds files anywhere under the working directory, by a
// piece of the path or its letters in order, so "@btngrp" finds
// src/ButtonGroup.tsx. CompletePath is asked several times per keystroke,
// so it only ever reads a list built in the background.
const (
	// indexCap bounds the walk of a very large tree (or of $HOME).
	indexCap = 30000
	// indexBudget bounds it in time, for a slow or networked disk.
	indexBudget = 5 * time.Second
	// indexStale is how old a list may be before a query starts another walk.
	indexStale = 10 * time.Second
	// fuzzyLimit is how many matches from the whole tree are offered.
	fuzzyLimit = 20
)

type indexed struct {
	path   string // relative, slash-separated; a directory ends in "/"
	low    string // path in lower case, without the trailing "/"
	hidden bool   // some part of it starts with a dot
}

type fileIndex struct {
	root     string
	files    []indexed
	built    time.Time
	took     time.Duration
	building chan struct{} // closed when the walk in flight ends
	// The last answer, so one keystroke does not rank the tree five times.
	query string
	hits  []string
}

var (
	indexMu sync.Mutex
	index   = &fileIndex{} // of one directory: /cd replaces it
)

// Indexing is closed when the first list of cwd's files is ready, and nil
// when there is nothing to wait for.
func Indexing(cwd string) <-chan struct{} {
	indexMu.Lock()
	defer indexMu.Unlock()
	if index.root != cwd || !index.built.IsZero() || index.building == nil {
		return nil
	}
	return index.building
}

// refreshIndex starts a walk of cwd when there is no list of it or the
// list is old. Callers hold indexMu.
func refreshIndex(cwd string) {
	if index.root != cwd {
		index = &fileIndex{root: cwd}
	}
	ix := index
	// A tree that is slow to walk is walked less often.
	if ix.building != nil || !ix.built.IsZero() && time.Since(ix.built) < max(indexStale, 20*ix.took) {
		return
	}
	done := make(chan struct{})
	ix.building = done
	go func() {
		start := time.Now()
		files := walkFiles(cwd, indexCap, start.Add(indexBudget))
		indexMu.Lock()
		defer indexMu.Unlock()
		ix.files, ix.built, ix.took = files, time.Now(), time.Since(start)
		ix.query, ix.hits, ix.building = "", nil, nil
		close(done)
	}()
}

// walkFiles lists what is under root, shallow entries first so that the
// cap drops the deepest, and hidden directories last so that a cache
// cannot use it up. .git, node_modules and whatever the project's ignore
// files exclude are left out, and symlinked directories are not followed.
func walkFiles(root string, limit int, deadline time.Time) []indexed {
	ign := ignore.For(root)
	var out []indexed
	queue, later := []string{""}, []string(nil)
	for len(queue)+len(later) > 0 && len(out) < limit && time.Now().Before(deadline) {
		if len(queue) == 0 {
			queue, later = later, nil
		}
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if name == ".git" || name == "node_modules" {
				continue
			}
			rel := path.Join(dir, name)
			if ok, _ := ign.Excluded(filepath.Join(root, filepath.FromSlash(rel)), e.IsDir()); ok {
				continue
			}
			it := indexed{path: rel, low: strings.ToLower(rel)}
			it.hidden = strings.HasPrefix(rel, ".") || strings.Contains(rel, "/.")
			if e.IsDir() {
				it.path += "/"
				if it.hidden {
					later = append(later, rel)
				} else {
					queue = append(queue, rel)
				}
			}
			out = append(out, it)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// searchFiles is the matches for partial from anywhere under cwd. A bare
// @, a directory listing, and an absolute or explicitly relative path are
// left to the listing of that one directory.
func searchFiles(cwd, partial string) []string {
	if cwd == "" || filepath.IsAbs(partial) || strings.HasSuffix(partial, "/") {
		return nil
	}
	for _, p := range []string{"./", "../", "~"} {
		if strings.HasPrefix(partial, p) {
			return nil
		}
	}
	indexMu.Lock()
	defer indexMu.Unlock()
	// A bare @ starts the walk too, so the list is there by the time
	// there are letters to match.
	refreshIndex(cwd)
	if len(partial) < 2 {
		return nil
	}
	if index.query != partial {
		index.query, index.hits = partial, rankFiles(index.files, partial)
	}
	return index.hits
}

// rankFiles orders the matches: names that start with what was typed,
// names that contain it, paths that do, then names and paths with its
// letters in order. Shorter paths come first within each.
func rankFiles(files []indexed, typed string) []string {
	q := strings.ToLower(typed)
	wantHidden := strings.HasPrefix(q, ".") || strings.Contains(q, "/.")
	var ranks [5][]string
	for _, f := range files {
		if f.hidden && !wantHidden {
			continue
		}
		base := f.low[strings.LastIndexByte(f.low, '/')+1:]
		rank := -1
		switch {
		case strings.HasPrefix(base, q):
			rank = 0
		case strings.Contains(base, q):
			rank = 1
		case strings.Contains(f.low, q):
			rank = 2
		case inOrder(base, q):
			rank = 3
		case len(q) >= 3 && inOrder(f.low, q):
			rank = 4
		}
		if rank >= 0 {
			ranks[rank] = append(ranks[rank], f.path)
		}
	}
	var out []string
	for _, r := range ranks {
		sort.Slice(r, func(i, j int) bool {
			if len(r[i]) != len(r[j]) {
				return len(r[i]) < len(r[j])
			}
			return r[i] < r[j]
		})
		out = append(out, r[:min(len(r), fuzzyLimit-len(out))]...)
		if len(out) == fuzzyLimit {
			break
		}
	}
	return slices.Clip(out)
}

// inOrder reports whether the letters of q appear in s in order.
func inOrder(s, q string) bool {
	for _, r := range q {
		i := strings.IndexRune(s, r)
		if i < 0 {
			return false
		}
		s = s[i+len(string(r)):]
	}
	return true
}
