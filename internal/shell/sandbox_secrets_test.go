package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// secretHome is a home directory with keys in it, made the user's.
func secretHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the home directory on Windows
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for name, text := range map[string]string{
		".ssh/id_rsa":                   "PRIVATE-KEY",
		".ssh/work":                     "PRIVATE-KEY",
		".ssh/known_hosts":              "HOSTS",
		".ssh/id_rsa.pub":               "PUBLIC",
		".netrc":                        "NETRC-PASSWORD",
		".config/gh/hosts.yml":          "GH-TOKEN",
		".config/janetcode/config.json": "API-KEY",
		".config/other/settings":        "ORDINARY",
		"vault/credentials":             "AWS-SECRET",
	} {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, "vault"), filepath.Join(home, ".aws")); err != nil {
		t.Skip(err)
	}
	return home
}

func TestBwrapHidesSecrets(t *testing.T) {
	for _, profile := range ProfileNames() {
		t.Run(profile, func(t *testing.T) {
			home := secretHome(t)
			sb := bwrapSandbox(t, profile)
			root := t.TempDir()
			out, _ := runIn(t, sb, root, "cd "+home+"; cat .ssh/id_rsa .ssh/work .netrc .config/gh/hosts.yml .config/janetcode/config.json .aws/credentials vault/credentials 2>&1")
			for _, secret := range []string{"PRIVATE-KEY", "NETRC-PASSWORD", "GH-TOKEN", "API-KEY", "AWS-SECRET"} {
				if strings.Contains(out, secret) {
					t.Errorf("a command read %s", secret)
				}
			}
			if out, err := runIn(t, sb, root, "cat "+home+"/.config/other/settings "+home+"/.ssh/known_hosts "+home+"/.ssh/id_rsa.pub"); err != nil || out != "ORDINARY\nHOSTS\nPUBLIC\n" {
				t.Errorf("what holds no secret: %v %q", err, out)
			}
			if _, err := runIn(t, sb, root, "echo x > "+home+"/.ssh/planted"); err == nil {
				t.Error("the empty directory in place of .ssh took a file")
			}
		})
	}
}

// Someone who works on a directory that is on the list means to.
func TestAProjectInsideASecretDirectoryIsNotHidden(t *testing.T) {
	home := secretHome(t)
	root := filepath.Join(home, ".config", "gh")
	out, err := runIn(t, bwrapSandbox(t, "workspace"), root, "cat hosts.yml; cat "+home+"/.netrc")
	if !strings.Contains(out, "GH-TOKEN") || strings.Contains(out, "NETRC") {
		t.Errorf("%v %q", err, out)
	}
}

func TestSeatbeltHidesSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the profile is macOS's")
	}
	home := secretHome(t)
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range ProfileNames() {
		p, _ := FindProfile(name)
		policy := SeatbeltPolicy(p, t.TempDir(), nil)
		ssh := strings.Index(policy, `(deny file-read* file-write* (subpath "`+real+`/.ssh"))`)
		hosts := strings.Index(policy, `(allow file-read* (subpath "`+real+`/.ssh/known_hosts"))`)
		if ssh < 0 || hosts < ssh || strings.LastIndex(policy, "(allow file-write* (subpath") > ssh {
			t.Errorf("%s: .ssh denied at %d, known_hosts allowed at %d in\n%s", name, ssh, hosts, policy)
		}
		if !strings.Contains(policy, `(deny file-read* file-write* (literal "`+real+`/.netrc"))`) || !strings.Contains(policy, real+`/vault"`) {
			t.Errorf("%s hides too little:\n%s", name, policy)
		}
	}
}

// Landlock only has rules that allow, so it cannot take a file away. That
// has to be said rather than left to be found out.
func TestLandlockSaysThatSecretsStayReadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere the note is that landlock is Linux only")
	}
	for _, backend := range []string{BackendLandlock, BackendBwrap} {
		s := &Sandbox{look: func(string) (string, error) { return "/bin/true", nil }, probe: func() bool { return true }, abi: func() int { return 6 }}
		if err := s.SetBackend(backend); err != nil {
			t.Skip(err)
		}
		said := strings.Contains(strings.Join(s.Notes(), "\n"), "~/.ssh")
		if want := backend == BackendLandlock; said != want {
			t.Errorf("%s: says that ~/.ssh can be read: %v, want %v (%q)", backend, said, want, s.Notes())
		}
	}
}
