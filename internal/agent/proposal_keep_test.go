package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The user's refused text is saved with the session's state, named in the
// message, and only the newest copies are kept; before, every refusal left
// a file in the system temp directory forever.
func TestKeepUserVersionLivesInSessionDirAndIsCapped(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{Archive: NewArchive(dir)}
	var last string
	for i := 0; i < maxKeptVersions+5; i++ {
		msg := a.keepUserVersion("/p/a.go", fmt.Sprintf("version %d\n", i))
		if !strings.Contains(msg, filepath.Join(dir, "yours")) {
			t.Fatalf("message %q does not name a file in the session dir", msg)
		}
		last = strings.TrimSuffix(strings.TrimPrefix(msg, " The user's version was kept at "), ".")
		// Distinct, increasing mtimes so "oldest" is well defined.
		at := time.Now().Add(time.Duration(i-100) * time.Second)
		os.Chtimes(last, at, at)
	}
	ents, err := os.ReadDir(filepath.Join(dir, "yours"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != maxKeptVersions {
		t.Fatalf("%d saved versions, want %d", len(ents), maxKeptVersions)
	}
	if data, err := os.ReadFile(last); err != nil || !strings.HasPrefix(string(data), "version ") {
		t.Fatalf("the newest copy is missing or wrong: %q %v", data, err)
	}
	if filepath.Ext(last) != ".go" {
		t.Fatalf("saved copy %q lost the file's extension", last)
	}
}
