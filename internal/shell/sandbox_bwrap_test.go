package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func bwrapSandbox(t *testing.T, profile string) *Sandbox {
	t.Helper()
	sb := &Sandbox{}
	if !sb.bwrapUsable() {
		t.Skip("bwrap cannot run on this machine")
	}
	if err := sb.SetBackend(BackendBwrap); err != nil {
		t.Fatal(err)
	}
	if err := sb.SetProfile(profile); err != nil {
		t.Fatal(err)
	}
	if err := sb.Enable(); err != nil {
		t.Fatal(err)
	}
	return sb
}

func runIn(t *testing.T, sb *Sandbox, root, command string) (string, error) {
	t.Helper()
	return runExtra(t, sb, root, nil, command)
}

func runExtra(t *testing.T, sb *Sandbox, root string, extra []string, command string) (string, error) {
	t.Helper()
	cmd, err := sb.CommandIn(context.Background(), root, extra, command)
	if err != nil {
		return "", err
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// outsideDir is a directory in no write root: not the project, and not
// the temp dir every test directory lives in.
func outsideDir(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	d, err := os.MkdirTemp(wd, "outside-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// A sandboxed command must not be able to plant a hook or a config key
// (core.fsmonitor, core.sshCommand) that git runs on the host later.
func TestBwrapGitConfigAndHooksReadOnly(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755)
	os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o644)
	if o, err := runIn(t, sb, root, "echo '[core]' >> .git/config"); err == nil {
		t.Fatalf(".git/config writable: %q", o)
	}
	if o, err := runIn(t, sb, root, "echo x > .git/hooks/pre-commit"); err == nil {
		t.Fatalf(".git/hooks writable: %q", o)
	}
	if o, err := runIn(t, sb, root, "echo x > .git/HEAD"); err != nil {
		t.Fatalf("the rest of .git must stay writable: %q %v", o, err)
	}
}

// writeProbe is a command whose target path is built at run time, so only
// the kernel can refuse it: no analysis of the command text sees a path.
func writeProbe(dir string) string {
	return `d=` + dir + `; f=$d/probe_$$.txt; echo x > "$f"`
}

// controlWriteOutside proves a probe is meaningful: with no sandbox at all,
// the same write into dir succeeds. A refusal under a sandbox then means
// the sandbox refused it, not that the directory was unwritable anyway.
func controlWriteOutside(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("sh", "-c", writeProbe(dir)).CombinedOutput(); err != nil {
		t.Skipf("control: the unsandboxed probe cannot write to %s: %v\n%s", dir, err, out)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "probe_*.txt"))
	if len(matches) == 0 {
		t.Fatalf("control: the unsandboxed probe left no file in %s", dir)
	}
	for _, m := range matches {
		os.Remove(m)
	}
}

func TestBwrapConfinesWrites(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root, out := t.TempDir(), outsideDir(t)
	os.MkdirAll(filepath.Join(root, ".janetcode"), 0o755)
	if o, err := runIn(t, sb, root, "echo in > inside.txt && cat inside.txt"); err != nil || strings.TrimSpace(o) != "in" {
		t.Fatalf("write in root: %q %v", o, err)
	}
	controlWriteOutside(t, out)
	if o, err := runIn(t, sb, root, writeProbe(out)); err == nil {
		t.Fatalf("write outside the roots succeeded: %q", o)
	}
	if m, _ := filepath.Glob(filepath.Join(out, "probe_*.txt")); len(m) > 0 {
		t.Fatal("file appeared outside the roots")
	}
	// The command analysis would refuse a named write into .janetcode, so
	// the mount is tested with a write the analysis cannot see.
	if o, err := runIn(t, sb, root, `p=.janet; p=${p}code; echo x > "$p/state"`); err == nil {
		t.Fatalf("write into .janetcode succeeded: %q", o)
	}
}

func TestBwrapStrictHasNoNetworkAndReadOnlyGit(t *testing.T) {
	sb := bwrapSandbox(t, "strict")
	root := t.TempDir()
	if err := exec.Command("git", "init", "-q", root).Run(); err != nil {
		t.Skip("git unavailable")
	}
	if o, err := runIn(t, sb, root, `d=.g; d=${d}it; touch "$d/x"`); err == nil {
		t.Fatalf(".git writable under strict: %q", o)
	}
	// A fresh network namespace also holds the kernel's fallback tunnel
	// devices (gre0, sit0, ...) when those modules are loaded on the host;
	// they are created down with no address or route, so they are not a way
	// out and are left out of the comparison.
	o, _ := runIn(t, sb, root, "cat /proc/net/dev | tail -n +3 | cut -d: -f1 | tr -d ' '")
	var ifaces []string
	for _, name := range strings.Fields(o) {
		switch name {
		case "gre0", "gretap0", "erspan0", "ip_vti0", "ip6_vti0", "sit0", "tunl0", "ip6tnl0", "ip6gre0":
			continue
		}
		ifaces = append(ifaces, name)
	}
	if len(ifaces) != 1 || ifaces[0] != "lo" {
		t.Fatalf("interfaces under strict = %q (all: %q), want only lo", ifaces, o)
	}
}

// Killing the sandboxed command kills what it left running.
func TestBwrapKillTakesChildren(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root := t.TempDir()
	marker := filepath.Join(root, "late")
	ctx, cancel := context.WithCancel(context.Background())
	cmd, err := sb.Command(ctx, root, "(sleep 1; touch late) & sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	cmd.Wait()
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a background child outlived the killed command")
	}
}

// A TMPDIR reached through a link is still a place to write: bwrap cannot
// mount on a link, and refused to start, so every command failed.
func TestBwrapStartsWithALinkedTempDir(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root, real := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "tmp")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("TMPDIR", link)
	if o, err := runIn(t, sb, root, `echo in > "$TMPDIR/f" && cat "$TMPDIR/f"`); err != nil || strings.TrimSpace(o) != "in" {
		t.Fatalf("write in the temporary directory: %q %v", o, err)
	}
	if _, err := os.Stat(filepath.Join(real, "f")); err != nil {
		t.Error(err)
	}
}

// A command that repoints a granted link does not choose what the next
// one may write.
func TestBwrapRootStaysWhereItWasGranted(t *testing.T) {
	sb := bwrapSandbox(t, "workspace")
	root, granted, out := t.TempDir(), outsideDir(t), outsideDir(t)
	link := filepath.Join(root, "shared")
	if err := os.Symlink(granted, link); err != nil {
		t.Skip(err)
	}
	run := func(cmd string) (string, error) { return runExtra(t, sb, root, []string{link}, cmd) }
	if o, err := run("echo in > shared/ok"); err != nil {
		t.Fatalf("write in the granted directory: %q %v", o, err)
	}
	if o, err := run("rm shared && ln -s " + out + " shared"); err != nil {
		t.Fatalf("%q %v", o, err)
	}
	if o, err := run("echo pwned > shared/f"); err == nil {
		t.Errorf("the write through the repointed link succeeded: %q", o)
	}
	if _, err := os.Stat(filepath.Join(out, "f")); err == nil {
		t.Error("a file was written outside the granted directory")
	}
}
