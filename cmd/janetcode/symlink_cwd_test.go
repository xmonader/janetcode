package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/headless"
	"github.com/xmonader/janetcode/internal/session"
)

// linkedProject is a git project whose script changes a tracked file, and a link to
// it, as a shell that went through the link leaves $PWD.
func linkedProject(t *testing.T) (real, link string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link = filepath.Join(dir, "real"), filepath.Join(dir, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	for name, data := range map[string]string{"tracked.txt": "original\n", "gen.sh": "echo changed > tracked.txt\n"} {
		if err := os.WriteFile(filepath.Join(real, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = real
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return real, link
}

// Started in a directory reached through a link, the program works on the
// real one: git names files by the real path, and under the other name
// explicit file mode, /undo and the proof notes knew none of them.
func TestE2EExplicitModeHoldsInASymlinkedDirectory(t *testing.T) {
	real, link := linkedProject(t)
	e2eServer(t, e2eStep{tool: "bash", args: `{"command":"sh gen.sh"}`}, e2eStep{text: "done"})
	t.Chdir(link)
	out, errOut, err := e2eRun(t, "-p", "go", "--yolo", "--file-mode", "explicit", "--admit", "other.txt", "--output-format", "stream-json")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(real, "tracked.txt")); string(b) != "original\n" {
		t.Errorf("tracked.txt = %q: a file that was not admitted was changed\n%s", b, out)
	}
	if !strings.Contains(out, "file mode explicit") {
		t.Errorf("the model was not told:\n%s", out)
	}
}

// A session recorded under the link, before the program resolved it, is
// still the directory's latest.
func TestE2EContinueFindsASessionRecordedUnderTheLink(t *testing.T) {
	_, link := linkedProject(t)
	e2eServer(t, e2eStep{text: "one"}, e2eStep{text: "two"})
	t.Chdir(link)
	id := func(args ...string) string {
		out, errOut, err := e2eRun(t, append(args, "--output-format", "json")...)
		if err != nil {
			t.Fatalf("run: %v\n%s", err, errOut)
		}
		var res headless.CLIResult
		if err := json.Unmarshal([]byte(out), &res); err != nil || res.SessionID == "" {
			t.Fatalf("envelope: %v %s", err, out)
		}
		return res.SessionID
	}
	first := id("-p", "hello")
	dir, err := session.Dir()
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := session.Open(dir, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMeta(func(m *session.Meta) { m.Cwd = link }); err != nil {
		t.Fatal(err)
	}
	if again := id("-p", "more", "--continue"); again != first {
		t.Errorf("--continue opened %s, want %s", again, first)
	}
}
