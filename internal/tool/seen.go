package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/diff"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// Seen remembers the content hash of every file the agent last read or
// wrote, so an edit can refuse to proceed when the file changed under it
// (the user edited it, a formatter ran, another session touched it).
// A nil *Seen disables the check.
type Seen struct {
	mu     sync.Mutex
	hashes map[string]string
	// reads is the read-set: the hash of each file the first time a read
	// tool showed it, kept apart from hashes because a write moves those
	// on. An editing subagent's merge-back checks it against the project
	// to find what changed under the subagent (see internal/occ).
	reads map[string]string
	// texts keeps the text behind each hash, for small files, so a shell
	// command that rewrites a file the agent has read can be shown as a
	// diff (see AfterCommand). kept is their total size, bounded by
	// maxKeptTotal so a session that reads a whole repository does not
	// hold it twice.
	texts map[string]string
	kept  int
	// byCommand names the shell command that changed a tracked file the
	// agent was not shown the change to, so the refusal can say so.
	byCommand map[string]string
	// stats is each tracked file's size and modification time when its
	// content was last seen. AfterCommand compares these first, so a
	// command that touched nothing costs one stat per file instead of
	// reading and hashing every one.
	stats map[string]fileStat
	// reported is, for each tracked file a command changed without the
	// agent being shown the result, the state AfterCommand last reported
	// ("gone", a content hash, or a stat for a file too big to hash).
	// The file stays unseen, so the write guard still refuses it, but a
	// later command that leaves it in that state is not blamed for it.
	reported map[string]string
	// rewrites counts the changes AfterCommand found that rewrote a
	// file's known text, as an edit does: not an append, which is what a
	// log written by a background job looks like, and not a file whose
	// earlier text was not kept, which cannot be told apart from one.
	rewrites int
	// outlined is the content hash of each file read_file has answered
	// with an outline, so asking again gets the text (see outline.go).
	outlined map[string]string
	// hashed counts the files AfterCommand had to read; tests use it to
	// show an unchanged set costs only stats.
	hashed int
}

// fileStat is what a stat says about a file at the moment its content was
// read. at is that moment: a file modified within racyWindow of it may
// have been modified again in the same timestamp tick without its mtime
// moving, so such an entry never proves a file unchanged.
type fileStat struct {
	size  int64
	mtime int64
	at    time.Time
}

func (f fileStat) matches(fi os.FileInfo) bool {
	return fi.Size() == f.size && fi.ModTime().UnixNano() == f.mtime
}

// trusted reports whether a matching stat proves the content unchanged.
func (f fileStat) trusted(fi os.FileInfo) bool {
	return f.matches(fi) && f.at.Sub(fi.ModTime()) >= racyWindow
}

const (
	maxKeptText    = 96 << 10
	maxKeptTotal   = 6 << 20
	maxTracked     = 1000 // files re-checked after one command
	maxNoteBytes   = 4000 // diffs one command's result may carry
	maxFileDiff    = 2500 // largest diff shown for a single file
	maxFilesListed = 8
	// maxHashBytes is the largest tracked file AfterCommand will read to
	// compare. A bigger one whose stat changed is reported as changed
	// without a diff, so a generated multi-megabyte file does not cost a
	// read and a hash after every command.
	maxHashBytes = 4 << 20
	racyWindow   = 2 * time.Second
	// afterCommandBudget bounds the check on the paths where the command
	// was cut short and the turn's own deadline may already be spent.
	afterCommandBudget = 10 * time.Second
)

// SeenBinder is a tool that keeps a Seen and can be rebuilt on another.
// A fork gets its own, so a diff a command shows the fork is not credited
// to the parent, which was not shown it.
type SeenBinder interface {
	WithSeen(*Seen) Tool
	BoundSeen() *Seen
}

// Fork is a Seen that starts with everything s knows and is independent
// from then on: what one side is shown afterwards, the other has not
// been. The read-set starts empty; it belongs to the agent that reads.
func (s *Seen) Fork() *Seen {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := &Seen{kept: s.kept, hashes: make(map[string]string, len(s.hashes)),
		texts: make(map[string]string, len(s.texts)), byCommand: make(map[string]string, len(s.byCommand))}
	for k, v := range s.hashes {
		f.hashes[k] = v
	}
	for k, v := range s.texts {
		f.texts[k] = v
	}
	for k, v := range s.byCommand {
		f.byCommand[k] = v
	}
	f.stats = make(map[string]fileStat, len(s.stats))
	for k, v := range s.stats {
		f.stats[k] = v
	}
	f.reported = make(map[string]string, len(s.reported))
	for k, v := range s.reported {
		f.reported[k] = v
	}
	f.outlined = maps.Clone(s.outlined)
	return f
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Record notes what the file looked like the last time the agent saw it.
func (s *Seen) Record(path string, data []byte) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hashes == nil {
		s.hashes = map[string]string{}
	}
	s.hashes[path] = hashBytes(data)
	s.keepLocked(path, data)
}

// keepLocked remembers the text of a small file and forgets any earlier
// claim that a command changed it: the agent now has the current content.
func (s *Seen) keepLocked(path string, data []byte) {
	delete(s.byCommand, path)
	delete(s.reported, path)
	s.noteStatLocked(path)
	s.kept -= len(s.texts[path])
	delete(s.texts, path)
	if len(data) > maxKeptText || s.kept+len(data) > maxKeptTotal || !utf8.Valid(data) || isBinary(data) {
		return
	}
	if s.texts == nil {
		s.texts = map[string]string{}
	}
	s.texts[path] = string(data)
	s.kept += len(data)
}

// noteStatLocked remembers the file's stat for AfterCommand. A file that
// cannot be stat'ed here (a remote path) simply has no entry and is
// compared by content, as before.
func (s *Seen) noteStatLocked(path string) {
	at := time.Now()
	fi, err := os.Stat(path)
	if err != nil {
		delete(s.stats, path)
		return
	}
	if s.stats == nil {
		s.stats = map[string]fileStat{}
	}
	s.stats[path] = fileStat{size: fi.Size(), mtime: fi.ModTime().UnixNano(), at: at}
}

// RecordRead is Record for a read tool: it also enters the file in the
// read-set, once, with the content the agent first saw.
func (s *Seen) RecordRead(path string, data []byte) {
	if s == nil {
		return
	}
	h := hashBytes(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hashes == nil {
		s.hashes = map[string]string{}
	}
	s.hashes[path] = h
	s.keepLocked(path, data)
	if s.reads == nil {
		s.reads = map[string]string{}
	}
	if _, ok := s.reads[path]; !ok {
		s.reads[path] = h
	}
}

// Reads is a copy of the read-set: every path a read tool showed, with
// the hash of what it first showed.
func (s *Seen) Reads() map[string]string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.reads))
	for p, h := range s.reads {
		out[p] = h
	}
	return out
}

// firstOutline reports whether path with this content has not been
// outlined yet, and notes that it now has been. It records nothing else:
// an outline is not a read of the file.
func (s *Seen) firstOutline(path string, data []byte) bool {
	h := hashBytes(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outlined[path] == h {
		return false
	}
	if s.outlined == nil {
		s.outlined = map[string]string{}
	}
	s.outlined[path] = h
	return true
}

// HashBytes is the hash Seen records, for a caller comparing content
// against a read-set entry.
func HashBytes(b []byte) string { return hashBytes(b) }

// Forget drops a path (after the file is deleted, or on undo).
func (s *Seen) Forget(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.hashes, path)
	s.kept -= len(s.texts[path])
	delete(s.texts, path)
	delete(s.byCommand, path)
	delete(s.stats, path)
	delete(s.reported, path)
	s.mu.Unlock()
}

// Read reports whether the agent has seen this file in this session.
func (s *Seen) Read(path string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.hashes[path]
	return ok
}

// Cause says why the file the agent is about to change is not the file it
// last saw. Each one needs a different thing done about it, so each gets
// its own message rather than one "read it again".
type Cause int

const (
	// CauseChanged: read earlier, different content now.
	CauseChanged Cause = iota
	// CauseDisappeared: read earlier, not there now.
	CauseDisappeared
	// CauseNeverRead: the agent has not looked at this file at all.
	CauseNeverRead
	// CauseDirectory: the path names a directory.
	CauseDirectory
	// CauseBinary: the file is not text.
	CauseBinary
)

// ErrPriorRead is a refusal to change a file the agent has not established
// the current contents of. Verb is "edit" or "write": the guidance differs,
// because an edit only has to match the region it replaces while a write
// replaces everything.
type ErrPriorRead struct {
	Path  string
	Verb  string
	Cause Cause
	// Command, for CauseChanged, is the agent's own shell command that
	// rewrote the file; empty when the cause is unknown.
	Command string
}

// reread is the verb-specific instruction that ends most of the messages.
func (e *ErrPriorRead) reread() string {
	if e.Verb == "write" {
		// write_file replaces the file, so a window of it is not enough:
		// whatever is outside the window is what gets thrown away.
		return "Read the whole file with read_file before writing it; write_file replaces everything, so a partial read is not enough here."
	}
	return "Read it again with read_file before editing — a partial read (offset/limit) around the part you are changing is enough."
}

func (e *ErrPriorRead) Error() string {
	switch e.Cause {
	case CauseDisappeared:
		return fmt.Sprintf("%s was read earlier in this session but is not there now: it was deleted, moved or renamed. Find out where it went before you %s it; writing would re-create it at the old path and leave the new one stale.", e.Path, e.Verb)
	case CauseNeverRead:
		return fmt.Sprintf("%s already exists and has not been read in this session, so writing it would replace content you have not seen. %s", e.Path, e.reread())
	case CauseDirectory:
		return fmt.Sprintf("%s is a directory, not a file. list_dir shows what is in it and glob finds files by pattern; name a file inside it to %s.", e.Path, e.Verb)
	case CauseBinary:
		done := "edited"
		if e.Verb == "write" {
			done = "written"
		}
		return fmt.Sprintf("%s is a binary file (a NUL byte in its first 4 KB), so it cannot be %s as text. Use bash if you really have to change it.", e.Path, done)
	default:
		if e.Command != "" {
			return fmt.Sprintf("%s was changed by your own command `%s` after you last read it (not by the user), and the change was too large to show in that command's output. %s", e.Path, e.Command, e.reread())
		}
		return fmt.Sprintf("%s changed on disk since you last read it: the user edited it, a formatter ran, or another session touched it. %s", e.Path, e.reread())
	}
}

// ErrChanged is the old single-cause error, kept as the name callers test
// for; it is now ErrPriorRead with CauseChanged.
type ErrChanged = ErrPriorRead

// CheckAt compares the file's current content with what was recorded and
// reports what is wrong with it, if anything. verb is "edit" or "write";
// ws says which machine to look on, so a remote file is not probed on
// this one.
//
// A file the agent has never read passes for an edit: an edit names the
// exact text it replaces, so it cannot silently destroy something it did
// not see, and the coach supplies the content when one misses. A write
// does not name anything, so overwriting an unread file is refused.
func (s *Seen) CheckAt(ctx context.Context, ws *Workspace, path, display, verb string) error {
	if s == nil {
		return nil
	}
	st, statErr := statOf(ctx, ws, path)
	if statErr == nil && st.IsDir() {
		return &ErrPriorRead{Path: display, Verb: verb, Cause: CauseDirectory}
	}
	s.mu.Lock()
	want, ok := s.hashes[path]
	cmd := s.byCommand[path]
	s.mu.Unlock()
	if !ok {
		if verb == "write" && statErr == nil {
			return &ErrPriorRead{Path: display, Verb: verb, Cause: CauseNeverRead}
		}
		return nil
	}
	data, err := readFileOf(ctx, ws, path)
	if err != nil {
		if os.IsNotExist(err) {
			return &ErrPriorRead{Path: display, Verb: verb, Cause: CauseDisappeared}
		}
		return nil // unreadable: the write will report the real problem
	}
	if isBinary(data) {
		return &ErrPriorRead{Path: display, Verb: verb, Cause: CauseBinary}
	}
	if hashBytes(data) != want {
		return &ErrPriorRead{Path: display, Verb: verb, Cause: CauseChanged, Command: cmd}
	}
	return nil
}

// Rewrites is how many rewrites of files the agent had read commands
// have made so far (see the rewrites field). A caller compares it before
// and after one command; the count is not a note the command can print.
func (s *Seen) Rewrites() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rewrites
}

// firstReport notes that path is in state now and reports whether that
// is news: false when an earlier command was already blamed for it.
func (s *Seen) firstReport(path, now string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reported[path] == now {
		return false
	}
	if s.reported == nil {
		s.reported = map[string]string{}
	}
	s.reported[path] = now
	return true
}

// AfterCommand is called once a shell command has finished. The commands a
// session runs itself (a formatter, a code generator, sed, a script that
// rewrites a file) change files the agent has read, and nothing told the
// agent: its next write_file was refused as if a stranger had edited the
// file, then cost a read and a rewrite of the whole file. A recorded
// session lost three such round trips in one turn after `ruff format`.
//
// Every tracked file is compared with what the agent last saw. A change
// small enough to show is returned as a diff for the command's output and
// the file counts as seen again, because the agent has now been shown
// exactly what changed: a write after that is safe and goes through. A
// change too large to show leaves the file stale, so the write is still
// refused (the agent has not seen the new content) but the refusal names
// the command. Nothing is ever overwritten that the agent was not shown.
//
// root only shortens the paths in the note. A remote workspace is not
// checked: its files are not read from here.
func (s *Seen) AfterCommand(ctx context.Context, ws *Workspace, root, command string) string {
	if s == nil || (ws != nil && !ws.Local()) {
		return ""
	}
	s.mu.Lock()
	paths := make([]string, 0, len(s.hashes))
	for p := range s.hashes {
		paths = append(paths, p)
	}
	s.mu.Unlock()
	if len(paths) > maxTracked {
		return ""
	}
	sort.Strings(paths)

	type change struct {
		path   string
		before string
		shown  bool // before is the whole earlier text
		after  []byte
		gone   bool
	}
	var changes []change
	for _, p := range paths {
		if ctx.Err() != nil {
			return ""
		}
		s.mu.Lock()
		want := s.hashes[p]
		before, shown := s.texts[p]
		st, haveStat := s.stats[p]
		s.mu.Unlock()
		fi, err := statOf(ctx, ws, p)
		if err != nil {
			if os.IsNotExist(err) && s.firstReport(p, "gone") {
				changes = append(changes, change{path: p, gone: true})
			}
			continue
		}
		if haveStat && st.trusted(fi) {
			// As the agent saw it, even if a change was reported since
			// (put back by cp -p or tar, keeping the old stamp): a change
			// after this is news.
			s.mu.Lock()
			delete(s.reported, p)
			s.mu.Unlock()
			continue
		}
		if fi.Size() > maxHashBytes {
			// Too big to compare by content. A stat that moved is a
			// change; one with no earlier stat to compare is left to
			// CheckAt, which hashes at the moment of the write.
			if haveStat && !st.matches(fi) && s.firstReport(p, fmt.Sprintf("stat %d %d", fi.Size(), fi.ModTime().UnixNano())) {
				changes = append(changes, change{path: p})
			}
			continue
		}
		data, err := readFileOf(ctx, ws, p)
		if err != nil {
			if os.IsNotExist(err) && s.firstReport(p, "gone") {
				changes = append(changes, change{path: p, gone: true})
			}
			continue
		}
		s.mu.Lock()
		s.hashed++
		s.mu.Unlock()
		if h := hashBytes(data); h != want {
			if s.firstReport(p, h) {
				changes = append(changes, change{path: p, before: before, shown: shown, after: data})
				if shown && !strings.HasPrefix(string(data), before) {
					s.mu.Lock()
					s.rewrites++
					s.mu.Unlock()
				}
			}
			continue
		}
		// Same content under a new stamp (a touch, a rebuild that wrote
		// the same bytes): note it, so the next command is a stat only.
		// Back to what the agent saw, so a change after this is news.
		s.mu.Lock()
		delete(s.reported, p)
		if s.stats == nil {
			s.stats = map[string]fileStat{}
		}
		s.stats[p] = fileStat{size: fi.Size(), mtime: fi.ModTime().UnixNano(), at: time.Now()}
		s.mu.Unlock()
	}
	if len(changes) == 0 {
		return ""
	}

	cmd, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	cmd = textfmt.TruncateTo(cmd, 100)
	blame := func(path string) {
		s.mu.Lock()
		if s.byCommand == nil {
			s.byCommand = map[string]string{}
		}
		s.byCommand[path] = cmd
		s.mu.Unlock()
	}
	var b strings.Builder
	left := maxNoteBytes
	for i, c := range changes {
		if i == maxFilesListed {
			fmt.Fprintf(&b, "(and %d more changed; read a file again before writing it)\n", len(changes)-i)
			for _, rest := range changes[i:] {
				if !rest.gone {
					blame(rest.path)
				}
			}
			break
		}
		name := displayPath(root, c.path)
		if c.gone {
			b.WriteString("- " + name + ": deleted or moved\n")
			continue
		}
		d := ""
		if c.shown && utf8.Valid(c.after) && !isBinary(c.after) {
			d = diff.Unified(name, c.before, string(c.after), 2)
		}
		if d != "" && len(d) <= maxFileDiff && len(d) <= left {
			left -= len(d)
			b.WriteString("- " + name + ":\n" + strings.TrimRight(d, "\n") + "\n")
			s.Record(c.path, c.after) // shown in full, so it counts as seen
			continue
		}
		b.WriteString("- " + name + ": changed, too large to show; read it again before writing it\n")
		blame(c.path)
	}
	return "\n[this command changed files you had read:\n" + strings.TrimRight(b.String(), "\n") + "]"
}
