package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func noEnv(string) string { return "" }
func noFile(string) bool  { return false }

func TestWindowsPrefersGitsBash(t *testing.T) {
	files := func(names ...string) func(string) bool {
		return func(p string) bool { return slices.Contains(names, p) }
	}
	git := func(at string) func(string) (string, error) {
		return func(n string) (string, error) {
			if n == "git" && at != "" {
				return at, nil
			}
			if n == "bash" { // the WSL launcher must never be chosen
				return `C:\Windows\System32\bash.exe`, nil
			}
			return "", errors.New("not found")
		}
	}
	const top = `D:\Tools\Git`
	all := files(top+`\bin\bash.exe`, top+`\git-cmd.exe`)
	for _, at := range []string{top + `\cmd\git.exe`, top + `\mingw64\bin\git.exe`, `D:/Tools/Git/cmd/git.exe`} {
		if s := shellFor("windows", git(at), noEnv, all); s.Path != top+`\bin\bash.exe` || s.Name != "bash" || s.PowerShell() {
			t.Errorf("git at %s: %+v", at, s)
		}
	}
	env := func(k string) string {
		if k == "LocalAppData" {
			return `C:\Users\u\AppData\Local`
		}
		return ""
	}
	const own = `C:\Users\u\AppData\Local\Programs\Git`
	if s := shellFor("windows", git(""), env, files(own+`\bin\bash.exe`, own+`\git-cmd.exe`)); s.Path != own+`\bin\bash.exe` {
		t.Errorf("a per-user install: %+v", s)
	}
	if s := shellFor("windows", git(`C:\scoop\shims\git.exe`), noEnv, files(`C:\scoop\bin\bash.exe`)); !s.PowerShell() {
		t.Errorf("a stray bash.exe was taken for Git's: %+v", s)
	}
	if s := shellFor("windows", git(""), noEnv, noFile); !s.PowerShell() {
		t.Errorf("no Git: %+v", s)
	}
}

func TestDrivePaths(t *testing.T) {
	for in, want := range map[string]string{
		"/c/Users/me":            "C:/Users/me",
		"rm -rf /c":              "rm -rf C:/",
		"rm -rf /c/ /d":          "rm -rf C:/ D:/",
		"cat /c/a /d/b /e/f":     "cat C:/a D:/b E:/f",
		`echo x > "/c/a b"`:      `echo x > "C:/a b"`,
		"echo x >/c/a":           "echo x >C:/a",
		"/proc/cygdrive/c/Users": "C:/Users",
		"/cygdrive/d/x":          "D:/x",
		"cp --target=/c/x a":     "cp --target=C:/x a",
		"src/c/x.go":             "src/c/x.go",
		"/cc/x":                  "/cc/x",
		"/etc/hosts ./c/d a/c":   "/etc/hosts ./c/d a/c",
		"ls C:/c/x":              "ls C:/c/x",
	} {
		if got := drivePaths(in); got != want {
			t.Errorf("drivePaths(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShellForPicksByOS(t *testing.T) {
	only := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	if s := shellFor("linux", only("bash", "sh"), noEnv, noFile); s.Name != "bash" || s.Path != "/bin/bash" || strings.Join(s.Args, " ") != "-o pipefail -c" {
		t.Fatalf("linux: %+v", s)
	}
	if s := shellFor("linux", only("sh"), noEnv, noFile); s.Name != "sh" || s.Path != "sh" || strings.Join(s.Args, " ") != "-c" {
		t.Fatalf("linux without bash: %+v", s)
	}
	if s := shellFor("windows", only("powershell"), noEnv, noFile); s.Name != "PowerShell" || s.Path != "/bin/powershell" || !s.encoded {
		t.Fatalf("windows: %+v", s)
	}
	if s := shellFor("windows", only("pwsh", "powershell"), noEnv, noFile); s.Path != "/bin/pwsh" {
		t.Fatalf("windows with pwsh: %+v", s)
	}
	if s := shellFor("windows", only(), noEnv, noFile); s.Path != "powershell" {
		t.Fatalf("windows with nothing on PATH: %+v", s)
	}
}

func TestPowerShellCommandIsEncodedWithExitStatus(t *testing.T) {
	s := shellFor("windows", func(string) (string, error) { return "", errors.New("nope") }, noEnv, noFile)
	cmd := s.Command(context.Background(), `go test ./... "quoted arg" $env:HOME`)
	args := cmd.Args
	if args[0] != "powershell" || args[len(args)-2] != "-EncodedCommand" {
		t.Fatalf("args = %v", args)
	}
	raw, err := base64.StdEncoding.DecodeString(args[len(args)-1])
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	script := string(utf16.Decode(u))
	if !strings.Contains(script, `go test ./... "quoted arg" $env:HOME`) || !strings.Contains(script, "exit $LASTEXITCODE") {
		t.Fatalf("script:\n%s", script)
	}
}

func TestShellCommandRunsHere(t *testing.T) {
	out, err := Command(context.Background(), "echo shell-ok").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "shell-ok") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if n := Default().Name; n != "bash" && n != "sh" && n != "PowerShell" {
		t.Fatalf("shell name %q", n)
	}
}

// The command reaches the shell as written: on Windows it travels through
// a command line that two programs split by rules of their own.
func TestCommandSurvivesTheTrip(t *testing.T) {
	if Default().PowerShell() {
		t.Skip("the command is bash")
	}
	for _, want := range []string{
		`a b`, `*`, `a\b`, `a\\b\`, `"q"`, `\"`, `\\"x\\`, `$HOME {a,b} ~ %PATH%`, "two\nlines", "tab\there", `é → ✓`, `/c/x`,
	} {
		for _, cmd := range []string{
			"printf '%s' '" + want + "'",
			"printf %s '" + want + "'",
			"cat <<'EOF'\n" + want + "\nEOF",
		} {
			out, err := Command(context.Background(), cmd).Output()
			if got := strings.TrimSuffix(string(out), "\n"); err != nil || got != want {
				t.Errorf("%q gave %q (%v), want %q", cmd, got, err, want)
			}
		}
	}
}

// The rewritten form means the same to every bash.
func TestMsysArgKeepsTheCommand(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs a bash that takes its arguments as they are")
	}
	for _, cmd := range []string{
		`printf '%s|' 'a\\b\' "\"q\"" $HOME`, "cat <<'EOF'\n\\\\x \"é\" 'y'\nEOF", `echo a; false | true; echo "$?\\"; exit 3`, `echo`,
	} {
		want, err1 := exec.Command(bash, "-c", cmd).CombinedOutput()
		arg := msysArg(cmd)
		if strings.Contains(arg, `\\`) || strings.Contains(arg, `"`) {
			t.Errorf("msysArg(%q) = %q still holds what gets lost", cmd, arg)
		}
		got, err2 := exec.Command(bash, "-c", arg).CombinedOutput()
		if string(got) != string(want) || (err1 == nil) != (err2 == nil) {
			t.Errorf("%q gave %q (%v), want %q (%v)", cmd, got, err2, want, err1)
		}
	}
}

func TestOverrideNamesAPosixShell(t *testing.T) {
	if _, ok := Override("  "); ok {
		t.Fatal("blank JANETCODE_SHELL should not override")
	}
	s, ok := Override(`C:\Program Files\Git\bin\bash.exe`)
	if !ok || s.Name != "bash" || strings.Join(s.Args, " ") != "-o pipefail -c" || s.encoded {
		t.Fatalf("git bash: %+v", s)
	}
	s, _ = Override(`C:\tools\busybox64.exe`)
	if cmd := s.Command(context.Background(), "echo hi"); strings.Join(cmd.Args[1:], " ") != "sh -c echo hi" {
		t.Fatalf("busybox argv = %q", cmd.Args)
	}
}
