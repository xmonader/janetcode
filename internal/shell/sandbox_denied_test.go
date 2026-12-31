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

func deny(sb *Sandbox, paths ...DeniedPath) {
	sb.SetDenied(func(string, []string) ([]DeniedPath, error) { return paths, nil })
}

func projectWith(t *testing.T, files ...string) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(outsideDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte("OLD\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Keeping a directory in its place must not make it writable.
func TestBwrapHidingOpensNothingForWriting(t *testing.T) {
	for profile, kept := range map[string][]string{
		"read-only": {"conf/app", ".janetcode/config.toml", ".git/config", ".git/hooks/y"},
		"workspace": {".janetcode/config.toml", ".git/config", ".git/hooks/y"},
		"strict":    {".janetcode/config.toml", ".git/config", ".git/hooks/y"},
	} {
		root := projectWith(t, "conf/secret", "conf/app", ".janetcode/sub/token", ".janetcode/config.toml", ".git/private/x", ".git/config", ".git/hooks/y")
		denied := []DeniedPath{{Path: filepath.Join(root, "conf/secret"), ByPlace: true}, {Path: filepath.Join(root, ".janetcode/sub/token"), ByPlace: true},
			{Path: filepath.Join(root, ".git/private"), Dir: true, ByPlace: true}}
		sb := bwrapSandbox(t, profile)
		deny(sb, denied...)
		out, err := runIn(t, sb, root, `for f in co?f/app .ja*/config.toml .g?t/config .g?t/hooks/y; do (echo NEW > "$f") 2>/dev/null; done; echo ran`)
		if err != nil || !strings.Contains(out, "ran") {
			t.Fatalf("%s: %q %v", profile, out, err)
		}
		for _, f := range kept {
			if b, _ := os.ReadFile(filepath.Join(root, f)); string(b) != "OLD\n" {
				t.Errorf("%s: %s was written: %q", profile, f, b)
			}
		}
	}
}

// Rules that overlap, with each other or with what is hidden anyway, left
// bubblewrap unable to start.
func TestBwrapStartsWithOverlappingRules(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root := projectWith(t, "secrets/key.pem", "home/.ssh/id_rsa", "home/.ssh/config", "home/.ssh/known_hosts", "home/.aws/credentials")
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	at := func(p string, dir bool) DeniedPath {
		return DeniedPath{Path: filepath.Join(root, p), Dir: dir, ByPlace: true}
	}
	for name, c := range map[string]struct {
		denied []DeniedPath
		config string // what ~/.ssh/config reads as
	}{
		"a directory and a file in it": {[]DeniedPath{at("secrets", true), at("secrets/key.pem", false)}, "OLD"},
		"the file first":               {[]DeniedPath{at("secrets/key.pem", false), at("secrets", true)}, "OLD"},
		"a key hidden anyway":          {[]DeniedPath{at("home/.ssh/id_rsa", false), at("home/.aws/credentials", false)}, "OLD"},
		"the whole of ~/.ssh":          {[]DeniedPath{at("home/.ssh", true)}, ""},
		"what is shown beside keys":    {[]DeniedPath{at("home/.ssh/config", false)}, ""},
	} {
		deny(sb, c.denied...)
		out, err := runIn(t, sb, project, "cat ~/.ssh/config 2>/dev/null; cat ~/.ssh/id_rsa ~/.aws/credentials 2>/dev/null | grep OLD && echo LEAK; echo ran")
		if err != nil || !strings.Contains(out, "ran") || strings.Contains(out, "LEAK") || strings.Contains(out, "OLD") != (c.config != "") {
			t.Errorf("%s: %q %v", name, out, err)
		}
	}
}

func TestTooManyDeniedFilesSaySo(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root := projectWith(t, "a")
	many := make([]DeniedPath, 4000)
	for i := range many {
		many[i] = DeniedPath{Path: filepath.Join(root, "a", strings.Repeat("x", i%200+1))}
	}
	deny(sb, many...)
	if _, err := sb.CommandIn(context.Background(), root, nil, "true"); err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Error(err)
	}
}

// Docker sees the mounts by the names the project was given.
func TestDockerHoldsADeniedFileInItsPlace(t *testing.T) {
	root := projectWith(t, "conf/secret", ".janetcode/sub/token")
	workspace, _ := FindProfile("workspace")
	denied := []hiddenPath{
		{path: filepath.Join(root, "conf/secret"), denied: true, held: []string{filepath.Join(root, "conf")}},
		{path: filepath.Join(root, ".janetcode/sub/token"), denied: true, held: []string{filepath.Join(root, ".janetcode/sub"), filepath.Join(root, ".janetcode")}},
	}
	sb := &Sandbox{look: func(string) (string, error) { return "docker", nil }}
	cmd, err := sb.docker(context.Background(), workspace, root, nil, denied, "true")
	if err != nil {
		t.Fatal(err)
	}
	args := " " + strings.Join(cmd.Args, " ") + " "
	if conf := filepath.Join(root, "conf"); !strings.Contains(args, " "+conf+":"+conf+" ") {
		t.Errorf("conf can be renamed: %s", args)
	}
	if strings.Contains(args, filepath.Join(root, ".janetcode", "sub")+":") {
		t.Errorf("a protected directory is mounted for writing: %s", args)
	}
}
