package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An admitted directory is listed in the system prompt with its file
// count. A file the agent creates inside it must not rewrite the prompt
// mid-session: the cached prefix would be re-billed on the next call.
func TestAdmitSystemIsStableWhenAdmittedDirGrows(t *testing.T) {
	a, _, root := admitAgent(t, &fake{}, map[string]string{"pkg/a.go": "package a\n"}, "pkg/")
	before := a.systemPrompt()
	if !strings.Contains(before, "pkg") {
		t.Fatalf("admitted dir missing from prompt:\n%s", before)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "b.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := a.systemPrompt(); after != before {
		t.Fatalf("system prompt changed when an admitted directory gained a file:\nbefore: %q\nafter:  %q", before, after)
	}
}
