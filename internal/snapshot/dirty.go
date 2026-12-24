package snapshot

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/gitx"
)

// Dirty lists the work tree's files that differ from the index or are
// untracked (ignored ones left out), as absolute paths. It is git status
// against the real index, so it costs a stat per tracked file, not a
// hash: cheap enough to run around a shell command.
func (r *Repo) Dirty(ctx context.Context) ([]string, error) {
	out, err := gitx.Run(ctx, r.Root, r.env, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range strings.Split(out, "\x00") {
		if len(e) < 4 {
			continue
		}
		paths = append(paths, filepath.Join(r.Root, filepath.FromSlash(e[3:])))
	}
	return paths, nil
}

// CommittedSince lists the files, as absolute paths, that commits made
// since start changed between from and HEAD. It lists none when HEAD does
// not descend from from by such commits alone: a branch switch, or older
// commits a merge or a pull brought in.
func (r *Repo) CommittedSince(ctx context.Context, from string, start time.Time) ([]string, error) {
	head, err := r.head(ctx)
	if err != nil || from == "" || head == from {
		return nil, err
	}
	base, err := gitx.Run(ctx, r.Root, r.env, "merge-base", from, head)
	if err != nil || base != from {
		return nil, nil // unrelated, or a move sideways or back
	}
	times, err := gitx.Run(ctx, r.Root, r.env, "log", "--format=%ct", from+".."+head)
	if err != nil {
		return nil, err
	}
	for _, s := range strings.Fields(times) {
		if n, err := strconv.ParseInt(s, 10, 64); err != nil || n < start.Unix() {
			return nil, nil
		}
	}
	out, err := gitx.Run(ctx, r.Root, r.env, "diff", "--name-only", "--no-renames", "-z", from, head)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, filepath.Join(r.Root, filepath.FromSlash(p)))
		}
	}
	return paths, nil
}

// ContentAt is path's content in snapshot s; ok is false when the
// snapshot holds no such file (it did not exist when the snapshot was
// taken, or it was ignored).
func (r *Repo) ContentAt(ctx context.Context, s Snap, path string) (data []byte, ok bool, err error) {
	rel, inside := r.rel(path)
	if !inside {
		return nil, false, nil
	}
	b, err := gitx.RunBytes(ctx, r.Root, r.env, "cat-file", "blob", s.Commit+":"+rel)
	if err != nil {
		if gitx.ExitCode(err) == 128 {
			return nil, false, nil
		}
		return nil, false, err
	}
	return b, true, nil
}
