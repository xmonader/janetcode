package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// aged writes a file and backdates it past the racy window, as any file
// the agent read a while ago would be.
var agedCalls atomic.Int64

func aged(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// One stamp per call: a coarse clock gives two writes the same.
	old := time.Now().Add(-time.Hour + time.Duration(agedCalls.Add(1))*10*time.Millisecond)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func trackFiles(t *testing.T, s *Seen, root string, n int) []string {
	t.Helper()
	var paths []string
	for i := 0; i < n; i++ {
		p := filepath.Join(root, fmt.Sprintf("f%04d.txt", i))
		aged(t, p, fmt.Sprintf("content %d\n", i))
		data, _ := os.ReadFile(p)
		s.RecordRead(p, data)
		paths = append(paths, p)
	}
	return paths
}

// A command that touched nothing must cost one stat per tracked file, not
// a read and a hash of each.
func TestAfterCommandUnchangedSetCostsOnlyStats(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	trackFiles(t, s, root, maxTracked)
	if note := s.AfterCommand(context.Background(), nil, root, "true"); note != "" {
		t.Fatalf("note for an unchanged tree: %q", note)
	}
	if s.hashed != 0 {
		t.Fatalf("hashed %d of %d unchanged files, want 0", s.hashed, maxTracked)
	}
}

func BenchmarkAfterCommandUnchanged(b *testing.B) {
	root := b.TempDir()
	s := &Seen{}
	for i := 0; i < maxTracked; i++ {
		p := filepath.Join(root, fmt.Sprintf("f%04d.txt", i))
		os.WriteFile(p, []byte(strings.Repeat("x", 4096)), 0o644)
		old := time.Now().Add(-time.Hour)
		os.Chtimes(p, old, old)
		data, _ := os.ReadFile(p)
		s.RecordRead(p, data)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.AfterCommand(context.Background(), nil, root, "true")
	}
}

// The stat shortcut must not hide a real change: a rewrite with a new
// size, a new mtime, or inside the racy window right after the read is
// still found.
func TestAfterCommandStillFindsChanges(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	paths := trackFiles(t, s, root, 3)

	// New size.
	os.WriteFile(paths[0], []byte("content 0 and more\n"), 0o644)
	// Same size, new mtime.
	os.WriteFile(paths[1], []byte("CONTENT 1\n"), 0o644)
	note := s.AfterCommand(context.Background(), nil, root, "sed -i x")
	for _, want := range []string{"f0000.txt", "f0001.txt"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %s:\n%s", want, note)
		}
	}
	if strings.Contains(note, "f0002.txt") {
		t.Errorf("unchanged file reported:\n%s", note)
	}

	// Read just now, rewritten in the same instant with the same size:
	// the mtime cannot be trusted to have moved.
	fresh := filepath.Join(root, "fresh.txt")
	os.WriteFile(fresh, []byte("aaaa\n"), 0o644)
	s.RecordRead(fresh, []byte("aaaa\n"))
	st, _ := os.Stat(fresh)
	os.WriteFile(fresh, []byte("bbbb\n"), 0o644)
	os.Chtimes(fresh, st.ModTime(), st.ModTime())
	if note := s.AfterCommand(context.Background(), nil, root, "x"); !strings.Contains(note, "fresh.txt") {
		t.Fatalf("a same-size rewrite inside the racy window was missed:\n%s", note)
	}
}

// A file past the size cap is never read: a changed stat makes it stale
// with no diff, and the write guard still refuses it.
func TestAfterCommandBigFileNotHashed(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	big := filepath.Join(root, "big.bin")
	aged(t, big, strings.Repeat("a", maxHashBytes+10))
	data, _ := os.ReadFile(big)
	s.RecordRead(big, data)

	if note := s.AfterCommand(context.Background(), nil, root, "true"); note != "" {
		t.Fatalf("unchanged big file reported: %q", note)
	}
	os.WriteFile(big, []byte(strings.Repeat("b", maxHashBytes+20)), 0o644)
	note := s.AfterCommand(context.Background(), nil, root, "gen")
	if !strings.Contains(note, "big.bin: changed, too large to show") {
		t.Fatalf("note = %q", note)
	}
	if s.hashed != 0 {
		t.Fatalf("hashed %d big files", s.hashed)
	}
	if err := s.CheckAt(context.Background(), nil, big, "big.bin", "write"); err == nil {
		t.Fatal("write guard let a stale big file through")
	}
}

// A command that rewrote a file and then timed out leaves the file
// changed; the result must carry the diff like any other command's.
func TestBashTimeoutStillReportsChangedFiles(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	aged(t, p, "one\n")
	s := &Seen{}
	data, _ := os.ReadFile(p)
	s.RecordRead(p, data)
	b := Bash{Root: root, Seen: s}
	out, err := b.Run(context.Background(), json.RawMessage(`{"command":"echo two > a.txt; sleep 30","timeout_ms":500}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "timed out") || !strings.Contains(out, "this command changed files you had read") || !strings.Contains(out, "+two") {
		t.Fatalf("timeout result lacks the diff:\n%s", out)
	}
}

// A change the note could not show stays unseen, so the write guard still
// refuses the file, but it is news only once: the commands after it did
// not change it again and must not be blamed for it. Seen in a session
// where one large file was reported "changed" after all 46 bash calls of
// a turn, cat and grep included.
func TestAfterCommandReportsAnUnshownChangeOnce(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	big := filepath.Join(root, "big.cpp")
	aged(t, big, strings.Repeat("line\n", maxKeptText/4))
	data, _ := os.ReadFile(big)
	s.RecordRead(big, data)
	gone := filepath.Join(root, "gone.txt")
	aged(t, gone, "x\n")
	s.RecordRead(gone, []byte("x\n"))

	aged(t, big, strings.Repeat("LINE\n", maxKeptText/4))
	os.Remove(gone)
	note := s.AfterCommand(context.Background(), nil, root, "python3 patch.py")
	if !strings.Contains(note, "big.cpp: changed, too large to show") || !strings.Contains(note, "gone.txt: deleted") {
		t.Fatalf("first note = %q", note)
	}
	if note := s.AfterCommand(context.Background(), nil, root, "cat other.h"); note != "" {
		t.Fatalf("a command that changed nothing was blamed: %q", note)
	}
	if err := s.CheckAt(context.Background(), nil, big, "big.cpp", "write"); err == nil {
		t.Fatal("write guard let an unseen change through")
	}

	aged(t, big, strings.Repeat("Line\n", maxKeptText/4))
	if note := s.AfterCommand(context.Background(), nil, root, "sed -i y"); !strings.Contains(note, "big.cpp") {
		t.Fatalf("a second change was missed: %q", note)
	}
	// Put back as the agent saw it, then changed the same way again.
	seen := strings.Repeat("line\n", maxKeptText/4)
	aged(t, big, seen)
	if note := s.AfterCommand(context.Background(), nil, root, "git checkout big.cpp"); strings.Contains(note, "big.cpp") {
		t.Fatalf("a restore was reported as a change: %q", note)
	}
	aged(t, big, strings.Repeat("Line\n", maxKeptText/4))
	if note := s.AfterCommand(context.Background(), nil, root, "sed -i y"); !strings.Contains(note, "big.cpp") {
		t.Fatalf("the same change after a restore was missed: %q", note)
	}
	data, _ = os.ReadFile(big)
	s.RecordRead(big, data)
	aged(t, big, string(data)+"more\n")
	if note := s.AfterCommand(context.Background(), nil, root, "echo >> big.cpp"); !strings.Contains(note, "big.cpp") {
		t.Fatalf("a change after a re-read was missed: %q", note)
	}
}

// Restored with its old stamp (cp -p, tar x), a file is as the agent saw
// it, so the same change made again is news, not a repeat.
func TestAfterCommandRestoreKeepingTheStampClearsTheReport(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	p := filepath.Join(root, "big.cpp")
	seen := strings.Repeat("line\n", maxKeptText/4)
	aged(t, p, seen)
	s.RecordRead(p, []byte(seen))
	orig, _ := os.Stat(p)
	aged(t, p, strings.Repeat("LINE\n", maxKeptText/4))
	if note := s.AfterCommand(context.Background(), nil, root, "patch"); !strings.Contains(note, "big.cpp") {
		t.Fatalf("change missed: %q", note)
	}
	// Put back byte for byte with the stamp the read saw, as cp -p does.
	if err := os.WriteFile(p, []byte(seen), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, orig.ModTime(), orig.ModTime()); err != nil {
		t.Fatal(err)
	}
	if note := s.AfterCommand(context.Background(), nil, root, "cp -p backup big.cpp"); note != "" {
		t.Fatalf("restore reported: %q", note)
	}
	aged(t, p, strings.Repeat("LINE\n", maxKeptText/4))
	if note := s.AfterCommand(context.Background(), nil, root, "patch"); !strings.Contains(note, "big.cpp") {
		t.Fatalf("the change made again after a restore was missed: %q", note)
	}
}

// Rewrites counts a file's known text being rewritten, as an edit does,
// and not an append (a log a background job writes) or a file whose text
// was not kept.
func TestAfterCommandRewritesCountsEditsNotAppends(t *testing.T) {
	root := t.TempDir()
	s := &Seen{}
	src := filepath.Join(root, "view.cpp")
	log := filepath.Join(root, "server.log")
	aged(t, src, "int a = 1;\n")
	aged(t, log, "started\n")
	s.RecordRead(src, []byte("int a = 1;\n"))
	s.RecordRead(log, []byte("started\n"))

	aged(t, log, "started\nGET /\n")
	s.AfterCommand(context.Background(), nil, root, "tail -1 server.log")
	if n := s.Rewrites(); n != 0 {
		t.Fatalf("a log append counted as %d rewrites", n)
	}
	aged(t, src, "int a = 2;\n")
	s.AfterCommand(context.Background(), nil, root, "sed -i s/1/2/ view.cpp")
	if n := s.Rewrites(); n != 1 {
		t.Fatalf("rewrites = %d after one edit, want 1", n)
	}
	s.AfterCommand(context.Background(), nil, root, "cat view.cpp")
	if n := s.Rewrites(); n != 1 {
		t.Fatalf("rewrites = %d after a cat, want 1", n)
	}
}
