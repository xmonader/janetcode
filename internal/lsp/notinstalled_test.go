package lsp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStartReportsMissingBinaryAsNotInstalled(t *testing.T) {
	_, err := start(context.Background(), t.TempDir(), []string{"no-such-language-server-xyz"}, nil)
	if !IsNotInstalled(err) {
		t.Fatalf("err = %v, want a not-installed error", err)
	}
	if got := err.Error(); got != "no-such-language-server-xyz is not installed" {
		t.Fatalf("message changed: %q", got)
	}
	// Still recognised after the manager wraps it for the caller.
	if !IsNotInstalled(fmt.Errorf("lsp: x: %w", err)) {
		t.Fatal("wrapped error lost its type")
	}
	if IsNotInstalled(fmt.Errorf("initialize: language server closed its output")) {
		t.Fatal("an unrelated failure counted as not installed")
	}
}

func TestNoticeOnceIsPerProjectAndServer(t *testing.T) {
	dir := t.TempDir()
	if !NoticeOnce(dir, "/proj/a", "pyright") {
		t.Fatal("first notice for a project must be shown")
	}
	if NoticeOnce(dir, "/proj/a", "pyright") {
		t.Fatal("second notice for the same project and server must be suppressed")
	}
	if !NoticeOnce(dir, "/proj/b", "pyright") {
		t.Fatal("another project has not been told yet")
	}
	if !NoticeOnce(dir, "/proj/a", "gopls") {
		t.Fatal("another server in the same project has not been told yet")
	}
	// The marker persists on disk, so a later session sees it.
	if NoticeOnce(dir, "/proj/b", "pyright") {
		t.Fatal("marker did not persist")
	}
}

func TestNoticeOnceShowsWhenMarkerCannotBeWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A state "directory" that is a file: nothing can be recorded, so the
	// note is never swallowed.
	for i := 0; i < 2; i++ {
		if !NoticeOnce(file, "/proj", "pyright") {
			t.Fatalf("call %d suppressed the note without a marker", i)
		}
	}
}
