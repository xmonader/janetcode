package difffuzz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// The compared functions run for real on inputs nobody chose. Reading
// their source for what they could reach (gopure.go) keeps most that touch
// the outside from being called, but source has more ways to reach a
// function than any such reading follows: a registry filled by an init, a
// method the standard library calls, a name in a string. So the test
// binary, and only it, runs in a sandbox of its own: the system's
// libraries read-only, the throwaway copy, an empty /tmp, and nothing else
// of the machine: no home directory, no sockets, no network, none of the
// session's environment. go itself runs outside, where it only compiles.
//
// Without a working bubblewrap nothing is fuzzed.

// sandboxSystem is what of the system the test binary sees, read-only.
var sandboxSystem = []string{"/usr", "/bin", "/lib", "/lib64", "/lib32", "/etc/localtime", "/etc/alternatives", "/etc/ld.so.cache", "/nix/store"}

// errNoSandbox says why nothing can be contained here.
var errNoSandbox = errors.New("it calls changed code with made-up inputs and needs bubblewrap (bwrap) to contain that")

// sandboxExec is the go test -exec value that runs a test binary with
// only dir, which is writable, and the system's libraries in view.
func sandboxExec(ctx context.Context, dir string) (string, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return "", errNoSandbox
	}
	args := []string{bwrap, "--unshare-all", "--die-with-parent", "--new-session", "--clearenv",
		"--setenv", "PATH", "/usr/bin:/bin", "--setenv", "HOME", "/tmp", "--setenv", "TMPDIR", "/tmp"}
	for _, p := range sandboxSystem {
		if _, err := os.Stat(p); err == nil {
			args = append(args, "--ro-bind", p, p)
		}
	}
	// The copy usually lies under /tmp, so it is mounted after it.
	args = append(args, "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--bind", dir, dir)
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	probe := append(append([]string{}, args[1:]...), "true")
	if out, err := exec.CommandContext(c, bwrap, probe...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w, which does not work here: %s", errNoSandbox, strings.TrimSpace(string(out)))
	}
	for i, a := range args {
		if strings.ContainsAny(a, `'"`) {
			return "", fmt.Errorf("the scratch directory %q has a quote in its name", dir)
		}
		args[i] = "'" + a + "'"
	}
	return strings.Join(args, " "), nil
}
