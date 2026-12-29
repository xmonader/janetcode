// Package shell runs command lines through the platform shell and judges
// them: which interpreter to use, how to supervise the process tree, what
// environment a model-run command sees, whether a command line is
// read-only, escapes the workspace or is catastrophic, and the optional
// docker/sandbox-exec sandbox around it. It knows nothing about tools.
package shell

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/xmonader/janetcode/internal/procgroup"
)

// Shell is the interpreter commands run through: bash (or sh) on Unix; on
// Windows the bash of Git for Windows, or PowerShell without it.
type Shell struct {
	// Name is shown to the model and the user ("bash", "PowerShell").
	Name string
	// Path is the executable; Args come before the command.
	Path string
	Args []string
	// encoded means the command is passed base64 UTF-16LE encoded
	// (PowerShell's -EncodedCommand), which sidesteps quoting rules.
	encoded bool
	// msys means Git's bash on Windows, see msysArg.
	msys bool
}

// Command builds the exec.Cmd for one command line.
func (s Shell) Command(ctx context.Context, command string) *exec.Cmd {
	args := append([]string(nil), s.Args...)
	if s.encoded {
		args = append(args, encodePowerShell(command))
	} else if s.msys {
		args = append(args, msysArg(command))
	} else {
		args = append(args, command)
	}
	return exec.CommandContext(ctx, s.Path, args...)
}

var (
	shellOnce    sync.Once
	defaultShell Shell
)

// Default picks the shell for this machine once. JANETCODE_SHELL, when
// set, names it instead (see Override).
func Default() Shell {
	shellOnce.Do(func() {
		if s, ok := Override(os.Getenv("JANETCODE_SHELL")); ok {
			defaultShell = s
			return
		}
		defaultShell = shellFor(runtime.GOOS, exec.LookPath, os.Getenv, isFile)
	})
	return defaultShell
}

// Override is the shell JANETCODE_SHELL names: a POSIX shell given the
// command after -c. On Windows it is how busybox-w32 or a bash that
// gitBash does not find is used. busybox.exe is run as `busybox.exe sh
// -c`, since it is a multi-call binary. Empty means no override.
func Override(path string) (Shell, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return Shell{}, false
	}
	// Either separator, whatever the OS: the name is only for display
	// and the busybox check.
	base := path[strings.LastIndexAny(path, `/\`)+1:]
	name := strings.TrimSuffix(strings.ToLower(base), ".exe")
	if strings.HasPrefix(name, "busybox") {
		return Shell{Name: "sh (busybox)", Path: path, Args: []string{"sh", "-c"}}, true
	}
	return Shell{Name: name, Path: path, Args: posixArgs(name), msys: runtime.GOOS == "windows"}, true
}

// msysArg is command in a form that survives the trip into Git's bash. A
// Windows program gets one command line, not a list of arguments. That
// bash splits it by its own rules, under which some runs of backslashes
// come out shorter than they went in, and it expands a * in an argument
// that needed no quotes. So where either could happen the command goes as
// a $'...' string that holds no quote and no two backslashes together.
func msysArg(command string) string {
	if strings.ContainsAny(command, " \t") && !strings.Contains(command, `\\`) && !strings.Contains(command, `\"`) && !strings.HasSuffix(command, `\`) {
		return command
	}
	return "eval $'" + strings.NewReplacer(`\`, `\x5c`, `'`, `\x27`, `"`, `\x22`).Replace(command) + "'"
}

// posixArgs are the flags before the command for a POSIX shell. Shells
// that have it run with pipefail, so `pytest | tail` exits with pytest's
// status and not tail's: without it every check that reads the exit code
// (the verdict, claim checks, the ledgers, CONFLICT) took a red test run
// piped through a display filter for a green one, as one live run's
// verdict did. Plain sh may not know the option, and an unknown option
// would stop every command, so it is left without.
func posixArgs(name string) []string {
	switch name {
	case "bash", "zsh", "ksh", "mksh":
		return []string{"-o", "pipefail", "-c"}
	}
	return []string{"-c"}
}

// ShellCommand is Default().Command.
func Command(ctx context.Context, command string) *exec.Cmd {
	return Default().Command(ctx, command)
}

// PowerShell reports whether this is PowerShell, whose syntax is its own.
func (s Shell) PowerShell() bool { return s.encoded }

// shellFor chooses by OS and what is installed. On Windows that is Git's
// bash first: models write bash, and the checks on a command read it as
// bash, so any other shell runs something they did not judge. Without it,
// pwsh (PowerShell 7) over Windows PowerShell 5. Elsewhere bash over sh.
func shellFor(goos string, lookPath func(string) (string, error), getenv func(string) string, exists func(string) bool) Shell {
	if goos == "windows" {
		if p := gitBash(lookPath, getenv, exists); p != "" {
			return Shell{Name: "bash", Path: p, Args: posixArgs("bash"), msys: true}
		}
		path := "powershell"
		if p, err := lookPath("pwsh"); err == nil {
			path = p
		} else if p, err := lookPath("powershell"); err == nil {
			path = p
		}
		return Shell{Name: "PowerShell", Path: path, Args: []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand"}, encoded: true}
	}
	if p, err := lookPath("bash"); err == nil {
		return Shell{Name: "bash", Path: p, Args: posixArgs("bash")}
	}
	return Shell{Name: "sh", Path: "sh", Args: []string{"-c"}}
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// gitBash finds the bash that comes with Git for Windows: beside the git
// on PATH (Git\cmd\git.exe or Git\mingw64\bin\git.exe), else where the
// installer puts it. A bash on PATH is not looked for, because the one
// Windows itself ships (System32\bash.exe) starts a Linux machine with
// another filesystem.
func gitBash(lookPath func(string) (string, error), getenv func(string) string, exists func(string) bool) string {
	var roots []string
	if git, err := lookPath("git"); err == nil {
		dir := strings.ReplaceAll(git, "/", `\`)
		for range 3 {
			i := strings.LastIndexByte(dir, '\\')
			if i < 0 {
				break
			}
			dir = dir[:i]
			roots = append(roots, dir)
		}
	}
	for _, v := range []struct{ env, sub string }{
		{"ProgramFiles", `\Git`}, {"ProgramW6432", `\Git`}, {"ProgramFiles(x86)", `\Git`}, {"LocalAppData", `\Programs\Git`},
	} {
		if base := getenv(v.env); base != "" {
			roots = append(roots, base+v.sub)
		}
	}
	for _, r := range roots {
		// git-cmd.exe marks the top of an installation, so a bash.exe
		// that merely sits near some other git is not taken for it.
		if p := r + `\bin\bash.exe`; exists(p) && exists(r+`\git-cmd.exe`) {
			return p
		}
	}
	return ""
}

// encodePowerShell wraps the command so its exit status reaches us the
// way a shell's would (native commands set $LASTEXITCODE, cmdlets only
// $?), then encodes it as PowerShell expects for -EncodedCommand.
func encodePowerShell(command string) string {
	script := "$ErrorActionPreference = 'Continue'\n" + command + "\nif ($LASTEXITCODE -ne $null) { exit $LASTEXITCODE } elseif (-not $?) { exit 1 } else { exit 0 }"
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Supervise puts cmd in its own process group so cancellation kills the
// whole tree, and bounds how long Wait blocks on pipes held open by
// orphaned grandchildren. Use it for any command a context may cancel.
func Supervise(cmd *exec.Cmd) {
	SetProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
}

// SetProcessGroup puts a command in its own process group, so cancelling
// it kills everything it started and not just the process itself.
func SetProcessGroup(cmd *exec.Cmd) { procgroup.KillOnCancel(cmd) }
