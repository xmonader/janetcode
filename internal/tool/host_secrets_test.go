package tool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/shell"
)

// A staged secrets file whose command never comes removes itself, one an
// earlier session left is swept, and the caller is not kept waiting.
func TestStagedSecretsDoNotOutliveAnAbandonedCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in on PATH is a shell script")
	}
	for _, sh := range []string{"sh", "bash", "busybox"} {
		bin, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		t.Run(sh, func(t *testing.T) {
			dir := t.TempDir()
			old := filepath.Join(dir, "janetcode-secrets.old123")
			other := filepath.Join(dir, "somebody-elses")
			hourAgo := time.Now().Add(-time.Hour)
			for _, p := range []string{old, other} {
				if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(p, hourAgo, hourAgo); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"-c", stageScript(2)}
			if sh == "busybox" {
				args = append([]string{"sh"}, args...)
			}
			cmd := exec.Command(bin, args...)
			cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR="+dir)
			cmd.Stdin = strings.NewReader("export TOKEN='v'\n")
			start := time.Now()
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took > 1500*time.Millisecond {
				t.Errorf("staging waited %v for the cleanup", took)
			}
			file := string(out)
			if filepath.Dir(file) != dir {
				t.Fatalf("staged at %q, want it in %s", file, dir)
			}
			st, err := os.Stat(file)
			if err != nil || st.Mode().Perm() != 0o600 {
				t.Fatalf("staged file: %v %v", st, err)
			}
			if data, _ := os.ReadFile(file); string(data) != "export TOKEN='v'\n" {
				t.Errorf("content %q", data)
			}
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				t.Errorf("the abandoned file is still there: %v", err)
			}
			if _, err := os.Stat(other); err != nil {
				t.Errorf("another program's file was removed: %v", err)
			}
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat(file); os.IsNotExist(err) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("the secrets file outlived its command")
				}
			}
		})
	}
}

// A command that comes after its secrets are gone says so and does not
// run: without them it would fail for a reason nobody could see, or worse,
// half succeed.
func TestSSHCommandRefusesToRunWithoutItsSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in on PATH is a shell script")
	}
	fs := installFakeSSH(t)
	tmp := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", tmp)
	shell.ClearSessionSecrets()
	t.Cleanup(shell.ClearSessionSecrets)
	shell.SetSessionSecret("JANETCODE_SECRET_TOK", "v")
	h, err := DialSSH("user@host")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := h.Command(context.Background(), "touch ran")
	if err != nil {
		t.Fatal(err)
	}
	staged, _ := filepath.Glob(filepath.Join(tmp, "janetcode-secrets.*"))
	if len(staged) != 1 {
		t.Fatalf("staged files: %v", staged)
	}
	if err := os.Remove(staged[0]); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "session secrets expired") {
		t.Errorf("err %v, output %q", err, out)
	}
	if _, err := os.Stat(filepath.Join(fs, "ran")); err == nil {
		t.Error("the command ran without its secrets")
	}
}
