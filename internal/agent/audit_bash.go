package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sort"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/snapshot"
)

// The audit's file/change records come from the file tools, which name
// their paths. A shell command names none, so for bash the work tree is
// read around the call instead: git status before and after, and the
// digest of every file either listed. A file that changed across the call
// gets a record like a file tool's, with the call's id.
//
// Limits, which the manual repeats: only in a git repository (a shadow
// store for a directory outside git has no index to compare with); ignored
// files are not seen; a background job still writing after its bash call
// returned is attributed to the next bash call; and a status listing more
// than bashAuditMax files is skipped rather than hashed.

const (
	bashAuditMax     = 500
	bashAuditTimeout = 5 * time.Second
)

// bashAuditState is the tree before a bash call: the dirty files' digests,
// and the commit every other file was as.
type bashAuditState struct {
	digests map[string]string
	head    string
	at      time.Time
}

// bashAuditBefore reads the dirty files' digests before a bash call; nil
// when the call is not audited this way.
func (a *Agent) bashAuditBefore(ctx context.Context, u llm.Block) *bashAuditState {
	owner := a
	if a.UndoOwner != nil {
		owner = a.UndoOwner
	}
	// A fork keeps no log; its changes are still its owner's to know of.
	if u.Name != "bash" || owner.Log == nil {
		return nil
	}
	repo := owner.userRepo()
	if repo == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, bashAuditTimeout)
	defer cancel()
	return readAuditState(ctx, repo)
}

// readAuditState is the tree as it is now, or nil when it cannot be read
// or too much of it is dirty.
func readAuditState(ctx context.Context, repo *snapshot.Repo) *bashAuditState {
	paths, err := repo.Dirty(ctx)
	if err != nil || len(paths) > bashAuditMax {
		return nil
	}
	head, err := repo.Head(ctx)
	if err != nil {
		return nil
	}
	st := &bashAuditState{digests: map[string]string{}, head: head, at: time.Now()}
	for _, p := range paths {
		st.digests[p] = fileDigest(p)
	}
	return st
}

// cleanContent is what a file that was not dirty held then: what the
// commit checked out had. The index is no answer once a command has run,
// which may have staged its own change or dropped the file from it.
func (st *bashAuditState) cleanContent(ctx context.Context, repo *snapshot.Repo, p string) (data []byte, existed bool, err error) {
	if st.head == "" {
		return nil, false, nil // no commit yet: every file is dirty
	}
	return repo.ContentAt(ctx, snapshot.Snap{Commit: st.head}, p)
}

// bashAuditAfter records a file/change event for every file whose
// content differs from before the call, and returns how many there were.
func (a *Agent) bashAuditAfter(ctx context.Context, u llm.Block, before *bashAuditState) int {
	if before == nil {
		return 0
	}
	owner := a
	if a.UndoOwner != nil {
		owner = a.UndoOwner
	}
	repo := owner.userRepo()
	if repo == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bashAuditTimeout)
	defer cancel()
	now, err := repo.Dirty(ctx)
	if err != nil || len(now) > bashAuditMax {
		return 0
	}
	// What git itself moved (a branch switch, a stash, a merge) is no edit
	// of the turn's, and leaves its first snapshot out of date.
	moved := shell.GitMovesFiles(shell.CommandOf(string(u.Input)))
	if moved {
		owner.noteGitMoved()
	}
	seen := map[string]bool{} // dirty now, or committed by the command
	var paths []string
	for _, p := range now {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	// What the command changed and committed is clean again, and its
	// change all the same.
	if !moved {
		committed, err := repo.CommittedSince(ctx, before.head, before.at)
		if err != nil {
			a.debugf("bash audit: %v", err)
		}
		for _, p := range committed {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	for p := range before.digests {
		if !seen[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	changed := 0
	for _, p := range paths {
		after := fileDigest(p)
		prev, ok := before.digests[p]
		var orig *bashOrigin
		switch {
		case !ok:
			data, existed, err := before.cleanContent(ctx, repo, p)
			if err != nil {
				continue
			}
			prev = contentDigest(data, existed)
			orig = &bashOrigin{existed: existed, before: data}
		case prev == "absent":
			orig = &bashOrigin{}
		}
		if prev != after {
			if orig == nil && !owner.gitMovedFiles() {
				// Changed since the last commit already: the snapshot
				// taken before the turn's first change has it.
				if snap := owner.cp.turnSnap(); snap != nil {
					if data, had, err := repo.ContentAt(ctx, *snap, p); err == nil {
						orig = &bashOrigin{existed: had, before: data}
					}
				}
			}
			// Clean now, it is as its commit has it: put back, or
			// brought by one.
			if orig != nil && !moved && seen[p] {
				// On the owner: a fork's changes are its parent's turn's.
				owner.noteBashOrigin(p, *orig)
			}
			a.logEvent(session.Event{Type: session.TypeFileChange, CallID: u.ID, Name: p, Arguments: prev + "->" + after})
			changed++
		}
	}
	return changed
}

// fileDigest is contentDigest of the file on disk, streamed.
func fileDigest(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return "absent"
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.IsDir() {
		return "absent"
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "unreadable"
	}
	return hex.EncodeToString(h.Sum(nil))
}
