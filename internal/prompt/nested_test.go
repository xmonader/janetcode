package prompt

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func nestedAt(dir string) *Nested { return &Nested{Dir: func() string { return dir }} }

func gitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Skipf("git init: %v %s", err, out)
	}
	return root
}

func TestNestedSendsOutermostFirstAndOnce(t *testing.T) {
	root := gitRepo(t)
	writeFiles(t, root, map[string]string{
		"AGENTS.md":           "root rules",
		"web/AGENTS.md":       "web rules\n@style.md",
		"web/CLAUDE.md":       "shadowed",
		"web/style.md":        "two spaces",
		"web/ui/CLAUDE.md":    "ui rules",
		"api/JANETCODE.md":    "api rules",
		"web/ui/forms/a.tsx":  "x",
		"web/other/AGENTS.md": "not on the path",
	})
	n := nestedAt(root)
	got := n.For([]string{"web/ui/forms/a.tsx"})
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	if want := "[project instructions: web/AGENTS.md — applies to files under web/]\nweb rules\ntwo spaces"; got[0] != want {
		t.Errorf("first = %q", got[0])
	}
	if !strings.Contains(got[1], "web/ui/CLAUDE.md") || !strings.Contains(got[1], "ui rules") {
		t.Errorf("second = %q", got[1])
	}
	if again := n.For([]string{filepath.Join(root, "web", "ui", "forms", "a.tsx")}); len(again) != 0 {
		t.Errorf("sent twice: %q", again)
	}
	// A file not yet written, in a directory not yet made, is still under api/.
	if got := n.For([]string{"api/new/deep/x.go"}); len(got) != 1 || !strings.Contains(got[0], "api rules") {
		t.Errorf("new file: %q", got)
	}
}

// The system prompt already holds the files from the root down to the
// working directory, whatever that is now.
func TestNestedSkipsWhatThePromptHolds(t *testing.T) {
	root := gitRepo(t)
	writeFiles(t, root, map[string]string{"AGENTS.md": "root", "web/AGENTS.md": "web", "web/ui/AGENTS.md": "ui", "api/AGENTS.md": "api"})
	dir := filepath.Join(root, "web")
	n := &Nested{Dir: func() string { return dir }}
	if got := n.For([]string{"../AGENTS.md", "AGENTS.md", "."}); len(got) != 0 {
		t.Fatalf("repeated the prompt: %q", got)
	}
	if got := n.For([]string{"ui/x", "../api/x"}); len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	dir = root // /cd
	if got := n.For([]string{"web/x"}); len(got) != 1 || !strings.Contains(got[0], "\nweb") {
		t.Fatalf("after cd: %q", got)
	}
	dir = filepath.Join(root, "web", "ui")
	if got := n.For([]string{"y"}); len(got) != 0 {
		t.Fatalf("after cd into ui: %q", got)
	}
}

func TestNestedLeavesStrangersFilesOut(t *testing.T) {
	root := gitRepo(t)
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"AGENTS.md": "STRANGER"})
	writeFiles(t, root, map[string]string{
		".gitignore":                   "/out/\nlocal/AGENTS.md\n",
		".aiignore":                    "secret/\n",
		"node_modules/dep/AGENTS.md":   "STRANGER",
		"web/vendor/dep/sub/AGENTS.md": "STRANGER",
		"web/AGENTS.md":                "web",
		"out/AGENTS.md":                "STRANGER",
		"local/AGENTS.md":              "STRANGER",
		"secret/AGENTS.md":             "STRANGER",
		"imports/AGENTS.md":            "@" + filepath.Join(outside, "AGENTS.md"),
		"same/x":                       "x",
		"AGENTS.md":                    "root",
	})
	for link, to := range map[string]string{
		"linkfile/AGENTS.md": filepath.Join(outside, "AGENTS.md"),
		"linkdir":            outside,
		"same/AGENTS.md":     filepath.Join(root, "AGENTS.md"),
		"dep":                filepath.Join(root, "node_modules", "dep"),
	} {
		p := filepath.Join(root, link)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, p); err != nil {
			t.Skip(err)
		}
	}
	n := nestedAt(root)
	got := n.For([]string{
		"node_modules/dep/x", "web/vendor/dep/sub/x", "out/x", "local/x", "secret/x",
		"linkfile/x", "linkdir/x", "same/x", "dep/x", filepath.Join(outside, "x"),
	})
	// The vendored copy under web/ still counts as work under web/.
	if len(got) != 1 || !strings.Contains(got[0], "web/AGENTS.md") {
		t.Fatalf("got %q", got)
	}
	if got := n.For([]string{"imports/x"}); len(got) != 1 || strings.Contains(got[0], "STRANGER") {
		t.Fatalf("import left the project: %q", got)
	}
}

func TestNestedOutsideARepositoryIsRootedAtTheWorkingDirectory(t *testing.T) {
	top := t.TempDir()
	writeFiles(t, top, map[string]string{"AGENTS.md": "above", "work/sub/AGENTS.md": "sub"})
	got := nestedAt(filepath.Join(top, "work")).For([]string{"sub/x", "../x"})
	if len(got) != 1 || !strings.Contains(got[0], "applies to files under sub/") {
		t.Fatalf("got %q", got)
	}
}

func TestNestedHoldsTheSizeLimits(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("x", maxInstructionBytes+100)
	writeFiles(t, root, map[string]string{"AGENTS.md": big, "a/AGENTS.md": big, "b/AGENTS.md": big})
	n := nestedAt(root)
	got := n.For([]string{"a/x"})
	if len(got) != 1 || !strings.Contains(got[0], "(truncated)") || len(got[0]) > maxInstructionBytes+200 {
		t.Fatalf("per file: %d blocks", len(got))
	}
	// The root's file and a/'s have used the total.
	if got := n.For([]string{"b/x"}); len(got) != 0 {
		t.Fatalf("over the total: %d bytes", len(got[0]))
	}
}

// What the conversation lost is sent again, and gives its share of the
// total back; what it still holds is not.
func TestNestedRetain(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("x", maxInstructionBytes)
	writeFiles(t, root, map[string]string{"a/AGENTS.md": big, "b/AGENTS.md": big, "c/AGENTS.md": "small"})
	n := nestedAt(root)
	if got := n.For([]string{"a/x", "b/x"}); len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	if got := n.For([]string{"c/x"}); len(got) != 0 {
		t.Fatalf("over the total: %q", got)
	}
	n.Retain(func(s string) bool { return strings.Contains(s, " b/AGENTS.md") })
	if got := n.For([]string{"a/x", "b/x", "c/x"}); len(got) != 1 || !strings.Contains(got[0], " a/AGENTS.md") {
		t.Fatalf("got %d", len(got))
	}
	n.Retain(func(string) bool { return false })
	if got := n.For([]string{"c/x"}); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}
