package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Hiding a file must not keep the sandbox from starting, or take away more
// than the file, however a home directory is laid out.
func TestBwrapStartsWithAnyHomeLayout(t *testing.T) {
	link := func(t *testing.T, home, to, name string) {
		t.Helper()
		if !filepath.IsAbs(to) {
			to = filepath.Join(home, to)
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(to); err != nil {
				if err := os.WriteFile(to, []byte("LINKED-SECRET"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		_ = os.RemoveAll(filepath.Join(home, name))
		if err := os.Symlink(to, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	for name, lay := range map[string]func(t *testing.T, home string){
		"a file linked into a hidden directory": func(t *testing.T, home string) { link(t, home, ".ssh/netrc", ".netrc") },
		"a directory linked into one": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".ssh", "aws"), 0o700); err != nil {
				t.Fatal(err)
			}
			link(t, home, ".ssh/aws", ".aws")
		},
		"a directory linked to the one above others": func(t *testing.T, home string) { link(t, home, ".config", ".kube") },
		"the configuration in a hidden directory":    func(t *testing.T, home string) { t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".ssh")) },
		"a file linked to the null device":           func(t *testing.T, home string) { link(t, home, "/dev/null", ".netrc") },
		"links to nothing":                           func(t *testing.T, home string) { link(t, home, "/no/such/file", ".netrc") },
	} {
		t.Run(name, func(t *testing.T) {
			home := secretHome(t)
			sb := bwrapSandbox(t, "workspace")
			lay(t, home)
			out, err := runIn(t, sb, t.TempDir(), "echo x >/dev/null && echo started; cat "+home+"/.netrc "+home+"/.ssh/* "+home+"/.kube/gh/* 2>/dev/null")
			if err != nil && !strings.Contains(out, "started") || !strings.Contains(out, "started") {
				t.Fatalf("%v %q", err, out)
			}
			for _, s := range []string{"SECRET", "PRIVATE-KEY", "GH-TOKEN"} {
				if strings.Contains(out, s) {
					t.Errorf("%s was read: %q", s, out)
				}
			}
		})
	}
}

// A program that looks for a login finds an empty file, not an error.
func TestAHiddenFileReadsAsEmpty(t *testing.T) {
	home := secretHome(t)
	if out, err := runIn(t, bwrapSandbox(t, "workspace"), t.TempDir(), "cat "+home+"/.netrc && echo read"); err != nil || out != "read\n" {
		t.Errorf("%v %q", err, out)
	}
}

// Skills are scripts a command is meant to run, and an ssh config is often a
// link into a repository of settings.
func TestWhatStaysReadableInHiddenDirectories(t *testing.T) {
	home := secretHome(t)
	dots := t.TempDir()
	skill := filepath.Join(home, ".config", "janetcode", "skills", "pdfs")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, text := range map[string]string{filepath.Join(skill, "run.sh"): "echo SKILL-RAN\n", filepath.Join(dots, "ssh_config"): "Host work\n"} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dots, "ssh_config"), filepath.Join(home, ".ssh", "config")); err != nil {
		t.Skip(err)
	}
	out, err := runIn(t, bwrapSandbox(t, "workspace"), t.TempDir(), "sh "+skill+"/run.sh; cat "+home+"/.ssh/config; cat "+home+"/.config/janetcode/config.json")
	if !strings.Contains(out, "SKILL-RAN\nHost work\n") || strings.Contains(out, "API-KEY") {
		t.Errorf("%v %q", err, out)
	}
}
