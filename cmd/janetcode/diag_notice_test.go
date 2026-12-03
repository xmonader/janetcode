package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/lsp"
)

// A missing language server is reported to the model once per project, not
// once per session: the same line in every session of the same project
// carries nothing the first one did not.
func TestDiagnoseNoteReportsMissingServerOncePerProject(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := lsp.Config{Servers: map[string]lsp.Server{
		"gone": {Command: []string{"no-such-language-server-xyz"}, Extensions: []string{".gone"}},
	}}
	root := t.TempDir()
	file := filepath.Join(root, "x.gone")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	session := func(root string) string {
		m := lsp.New(root, cfg)
		defer m.Close()
		return diagnoseNote(m)(context.Background(), file)
	}
	if got := session(root); !strings.Contains(got, "no-such-language-server-xyz is not installed") {
		t.Fatalf("first session: %q", got)
	}
	if got := session(root); got != "" {
		t.Fatalf("second session repeated the note: %q", got)
	}
	// Another project has not been told yet.
	other := t.TempDir()
	file = filepath.Join(other, "x.gone")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := session(other); !strings.Contains(got, "is not installed") {
		t.Fatalf("other project: %q", got)
	}
}
