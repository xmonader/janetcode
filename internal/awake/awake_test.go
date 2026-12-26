//go:build !windows

package awake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const helperEnv = "JANETCODE_AWAKE_TEST_HELPER"

func helperCommand(mode string, extraEnv ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestAwakeHelperProcess$")
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", helperEnv + "=" + mode}, extraEnv...)
	return cmd
}

func TestAwakeHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "cat":
		if pf := os.Getenv("JANETCODE_AWAKE_PIDFILE"); pf != "" {
			_ = os.WriteFile(pf, []byte(strconv.Itoa(os.Getpid())), 0o644)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "refuse":
		fmt.Fprintln(os.Stderr, "Failed to inhibit: Access denied")
		os.Exit(1)
	case "probe-ok":
		os.Exit(0)
	case "sleep":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "orphan-parent":
		pidFile := os.Getenv("JANETCODE_AWAKE_PIDFILE")
		sd := os.Getenv("JANETCODE_AWAKE_SD")
		k := New(Options{
			GOOS:       "linux",
			SystemdDir: sd,
			LookPath:   func(string) (string, error) { return "/fake/systemd-inhibit", nil },
			Command: func(name string, args ...string) *exec.Cmd {
				return helperCommand("cat", "JANETCODE_AWAKE_PIDFILE="+pidFile)
			},
		})
		_ = k.Acquire()
		fmt.Println("acquired")
		select {}
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met within " + timeout.String())
}

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil
}

func TestReferenceCountedSharedInhibitor(t *testing.T) {
	sd := t.TempDir()
	var starts atomic.Int32
	var gotName string
	var gotArgs []string
	k := New(Options{
		GOOS:       "linux",
		SystemdDir: sd,
		LookPath:   func(name string) (string, error) { return "/fake/" + name, nil },
		Command: func(name string, args ...string) *exec.Cmd {
			starts.Add(1)
			gotName, gotArgs = name, args
			return helperCommand("cat")
		},
	})
	rel1 := k.Acquire()
	rel2 := k.Acquire()
	waitFor(t, 5*time.Second, func() bool { return starts.Load() == 1 && k.curRunning() })
	time.Sleep(50 * time.Millisecond)
	if n := starts.Load(); n != 1 {
		t.Fatalf("two overlapping holds started %d children, want 1", n)
	}
	if gotName != "/fake/systemd-inhibit" {
		t.Fatalf("program = %q", gotName)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--what=idle") || !strings.Contains(joined, "--mode=block") || !strings.Contains(joined, "--who=janetcode") {
		t.Fatalf("args = %q", gotArgs)
	}
	if strings.Contains(joined, "--what=sleep") || strings.Contains(joined, "sleep:") || strings.Contains(joined, ":sleep") || strings.Contains(joined, "handle-lid") {
		t.Fatalf("args inhibit deliberate sleep or lid close: %q", gotArgs)
	}
	if gotArgs[len(gotArgs)-1] != "cat" {
		t.Fatalf("last arg = %q, want cat reading the pipe", gotArgs[len(gotArgs)-1])
	}

	rel1()
	rel1() // idempotent
	time.Sleep(100 * time.Millisecond)
	if !k.curRunning() {
		t.Fatal("releasing one of two holds released the inhibitor")
	}
	rel2()
	waitFor(t, 5*time.Second, func() bool { return !k.curRunning() })

	rel3 := k.Acquire()
	waitFor(t, 5*time.Second, func() bool { return starts.Load() == 2 && k.curRunning() })
	rel3()
	waitFor(t, 5*time.Second, func() bool { return !k.curRunning() })
}

func (k *Keeper) curRunning() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cur != nil
}

func TestKillParentChildExitsFromPipeEOF(t *testing.T) {
	sd := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	parent := helperCommand("orphan-parent",
		"JANETCODE_AWAKE_PIDFILE="+pidFile,
		"JANETCODE_AWAKE_SD="+sd,
	)
	parent.Stdout = os.Stdout
	parent.Stderr = os.Stderr
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })

	var childPid int
	waitFor(t, 5*time.Second, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err == nil {
			childPid = n
		}
		return childPid > 0 && pidAlive(childPid)
	})

	if err := parent.Process.Kill(); err != nil { // SIGKILL, like kill -9
		t.Fatalf("kill parent: %v", err)
	}
	_ = parent.Wait()

	waitFor(t, 5*time.Second, func() bool {
		err := syscall.Kill(childPid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return true
		}
		// Reaping by init is not instant; a zombie has exited too.
		stat, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", childPid))
		return rerr == nil && bytes.Contains(stat, []byte(") Z "))
	})
}

func TestMissingBinaryAndNoSystemdAreSilentForTurn(t *testing.T) {
	k := New(Options{
		GOOS: "linux",
		LookPath: func(string) (string, error) {
			return "", errors.New("not found")
		},
		Command: func(string, ...string) *exec.Cmd {
			t.Error("Command called when binary is missing")
			return nil
		},
	})
	rel := k.Acquire()
	rel()
	waitFor(t, 3*time.Second, func() bool { return strings.Contains(k.lastErrNow(), "not on PATH") })
	detail, ok := k.Report(context.Background())
	if ok || !strings.Contains(detail, "not on PATH") {
		t.Fatalf("Report = %q, %v", detail, ok)
	}

	sd := filepath.Join(t.TempDir(), "no-systemd")
	k2 := New(Options{
		GOOS:       "linux",
		SystemdDir: sd,
		LookPath:   func(name string) (string, error) { return "/fake/" + name, nil },
		Command: func(string, ...string) *exec.Cmd {
			t.Error("Command called when systemd is absent")
			return nil
		},
	})
	rel2 := k2.Acquire()
	defer rel2()
	waitFor(t, 3*time.Second, func() bool { return strings.Contains(k2.lastErrNow(), "systemd is not running") })
	detail2, ok2 := k2.Report(context.Background())
	if ok2 || !strings.Contains(detail2, "systemd is not running") {
		t.Fatalf("Report = %q, %v", detail2, ok2)
	}
}

func TestRefusalRecordedAndReportedOnlyByDoctor(t *testing.T) {
	sd := t.TempDir()
	k := New(Options{
		GOOS:       "linux",
		SystemdDir: sd,
		LookPath:   func(name string) (string, error) { return "/fake/" + name, nil },
		Command: func(name string, args ...string) *exec.Cmd {
			return helperCommand("refuse")
		},
	})
	rel := k.Acquire()
	defer rel()
	waitFor(t, 5*time.Second, func() bool { return strings.Contains(k.lastErrNow(), "Access denied") })
	detail, ok := k.Report(context.Background())
	if ok || !strings.Contains(detail, "Access denied") {
		t.Fatalf("Report = %q, %v", detail, ok)
	}
}

func TestDoctorReportHealthy(t *testing.T) {
	sd := t.TempDir()
	var sawWhat string
	k := New(Options{
		GOOS:       "linux",
		SystemdDir: sd,
		LookPath:   func(name string) (string, error) { return "/fake/" + name, nil },
		Command: func(name string, args ...string) *exec.Cmd {
			for _, a := range args {
				if strings.HasPrefix(a, "--what=") {
					sawWhat = a
				}
			}
			return helperCommand("probe-ok")
		},
	})
	detail, ok := k.Report(context.Background())
	if !ok || !strings.Contains(detail, "--what=idle") {
		t.Fatalf("Report = %q, %v", detail, ok)
	}
	if sawWhat != "--what=idle" {
		t.Fatalf("probe --what = %q, want --what=idle", sawWhat)
	}
}

func TestMacOSArgsAndRelease(t *testing.T) {
	var gotName string
	var gotArgs []string
	var childEnvGot []string
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret-ant")
	t.Setenv("JANETCODE_WEB_TOKEN", "web-secret-tok")
	t.Setenv("TERM", "xterm-kitty")
	k := New(Options{
		GOOS:     "darwin",
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Command: func(name string, args ...string) *exec.Cmd {
			gotName, gotArgs = name, args
			cmd := helperCommand("sleep")
			return cmd
		},
	})
	rel := k.Acquire()
	waitFor(t, 5*time.Second, func() bool { return k.curRunning() })
	if gotName != "/usr/bin/caffeinate" || len(gotArgs) != 3 || gotArgs[0] != "-i" || gotArgs[1] != "-w" || gotArgs[2] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("caffeinate args: %q %q", gotName, gotArgs)
	}
	k.mu.Lock()
	childEnvGot = append([]string(nil), k.cur.cmd.Env...)
	k.mu.Unlock()
	for _, kv := range childEnvGot {
		if strings.Contains(kv, "sk-secret-ant") || strings.Contains(kv, "web-secret-tok") || strings.HasPrefix(kv, "TERM=") {
			t.Fatalf("secret or terminal env leaked to child: %q", kv)
		}
	}
	rel()
	waitFor(t, 5*time.Second, func() bool { return !k.curRunning() })

	if detail, ok := k.Report(context.Background()); !ok || !strings.Contains(detail, "caffeinate") {
		t.Fatalf("darwin Report = %q, %v", detail, ok)
	}
}

func TestDefaultOffUnderTestAndUnsupportedOS(t *testing.T) {
	rel := Default().Acquire()
	rel()
	if _, ok := Default().Report(context.Background()); !ok {
		t.Fatal("Default under test reported failure")
	}
	k := New(Options{GOOS: "plan9"})
	k.Acquire()()
	if detail, ok := k.Report(context.Background()); !ok || !strings.Contains(detail, "not supported") {
		t.Fatalf("unsupported Report = %q, %v", detail, ok)
	}
}
