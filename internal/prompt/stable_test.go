package prompt

import (
	"os"
	"path/filepath"
	"testing"
)

// Two assemblies of the system prompt for the same tree are byte-identical,
// with several instruction files at different depths and of different kinds.
func TestSystemIsDeterministicAcrossCalls(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	for _, p := range []string{"AGENTS.md", "CLAUDE.md", "a/AGENTS.md", "a/b/CLAUDE.md"} {
		os.WriteFile(filepath.Join(root, p), []byte("rules in "+p+"\n"), 0o644)
	}
	join := func() string {
		s := ""
		for _, sec := range Sections(sub, Override{}) {
			s += sec.Name + "\x00" + sec.Text + "\x00"
		}
		return s
	}
	first := join()
	for i := 0; i < 20; i++ {
		if got := join(); got != first {
			t.Fatalf("assembly %d differs from the first", i)
		}
	}
}
