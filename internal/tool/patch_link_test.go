package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A patch that changes a file through its link and then removes the file
// by its own name removes the file, not the link.
func TestPatchThroughALinkThenRemoveTheTarget(t *testing.T) {
	const update = "*** Begin Patch\n*** Update File: CLAUDE.md\n@@\n-one\n+ONE\n"
	for name, c := range map[string]struct{ rest, moved string }{
		"delete": {"*** Delete File: AGENTS.md\n*** End Patch", ""},
		"move":   {"*** Update File: AGENTS.md\n*** Move to: RULES.md\n@@\n-two\n+TWO\n*** End Patch", "ONE\nTWO\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("one\ntwo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md")); err != nil {
				t.Skip(err)
			}
			in, _ := json.Marshal(map[string]string{"input": update + c.rest})
			if _, err := (ApplyPatch{Root: root}).Run(context.Background(), in); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(root, "AGENTS.md")); err == nil {
				t.Error("AGENTS.md is still there")
			}
			if _, err := os.Lstat(filepath.Join(root, "CLAUDE.md")); err != nil {
				t.Error("the link was removed, which the patch did not ask for")
			}
			if c.moved != "" {
				if got, _ := os.ReadFile(filepath.Join(root, "RULES.md")); string(got) != c.moved {
					t.Errorf("RULES.md = %q, want %q", got, c.moved)
				}
			}
		})
	}
}
