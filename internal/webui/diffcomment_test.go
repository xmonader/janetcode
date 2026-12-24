package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

// The web UI takes the same /diff comment commands; its own /diff sheet
// still shows the patch.
func TestWebDiffComments(t *testing.T) {
	s, root := planServer(t)
	gitxtest.InitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"/diff comment new.txt:1 say more", "/diff comments"} {
		if err := s.runCommand(cmd); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.sheetText(t); !strings.Contains(got, "new.txt:1") || !strings.Contains(got, "say more") {
		t.Fatalf("sheet:\n%s", got)
	}
	if n := len(s.opts.Agent.DiffComments()); n != 1 {
		t.Fatalf("%d comments", n)
	}
}
