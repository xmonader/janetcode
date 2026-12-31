package shell

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// deniedSandbox is a project with a committed secret, one in a directory a
// rule names by its place, and a sandbox told to hide both.
func deniedSandbox(t *testing.T, sb *Sandbox) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(outsideDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "conf", "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".env", "conf/secrets/key"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("TOPSECRET\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x")
	sb.SetDenied(func(string, []string) ([]DeniedPath, error) {
		var out []DeniedPath
		if exists(filepath.Join(root, ".env")) {
			out = append(out, DeniedPath{Path: filepath.Join(root, ".env")})
		}
		if exists(filepath.Join(root, "conf", "secrets")) {
			out = append(out, DeniedPath{Path: filepath.Join(root, "conf", "secrets"), Dir: true, ByPlace: true})
		}
		return out, nil
	})
	return root
}

func TestBwrapHidesDeniedFiles(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root := deniedSandbox(t, sb)
	for _, c := range []string{
		"cat .e* conf/secrets/* conf/*/key; grep -r TOPSECRET --exclude-dir=.git .",
		"chmod 644 .env; cat .env",
		"cp .env x; mv .env y; cat x y",
		"mv conf c; cat c/secrets/key", "cat conf/secrets/key c/secrets/key",
		"mv conf/secrets s; cat s/key conf/secrets/key",
	} {
		if out, _ := runIn(t, sb, root, c); strings.Contains(out, "TOPSECRET") {
			t.Errorf("%s: %s", c, out)
		}
	}
	if out, err := runIn(t, sb, root, "echo ran > made && cat made"); err != nil || strings.TrimSpace(out) != "ran" {
		t.Errorf("an ordinary command: %q %v", out, err)
	}
	// What stands in for a file must not be committed in its place.
	_, _ = runIn(t, sb, root, "git -c user.name=t -c user.email=t@t commit -qam all; git add -A; git -c user.name=t -c user.email=t@t commit -qm all")
	for _, f := range []string{".env", "conf/secrets/key"} {
		cmd := exec.Command("git", "show", "HEAD:"+f)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "TOPSECRET\n" {
			t.Errorf("%s in the last commit: %q %v", f, out, err)
		}
		if b, _ := os.ReadFile(filepath.Join(root, f)); string(b) != "TOPSECRET\n" {
			t.Errorf("%s on the disk: %q", f, b)
		}
	}
}

func TestNothingRunsWhenDeniedFilesCannotBeHidden(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	sb.SetDenied(func(string, []string) ([]DeniedPath, error) { return nil, errors.New("too many files") })
	if _, err := sb.CommandIn(context.Background(), t.TempDir(), nil, "true"); err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Error(err)
	}
}

func TestDockerAndSeatbeltAreToldWhatIsDenied(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := FindProfile("workspace")
	denied := []hiddenPath{{path: filepath.Join(root, ".env"), denied: true}}
	if pol := seatbeltPolicy(workspace, root, nil, denied, 0); !strings.Contains(pol, "(deny file-read* file-write* (literal "+sbString(denied[0].path)+"))") {
		t.Error(pol)
	}
	sb := &Sandbox{look: func(string) (string, error) { return "docker", nil }}
	cmd, err := sb.docker(context.Background(), workspace, root, nil, denied, "true")
	if err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(cmd.Args, " "); !strings.Contains(args, filepath.Join("sandbox-closed", "file")+":"+denied[0].path+":ro") {
		t.Error(args)
	}
}
