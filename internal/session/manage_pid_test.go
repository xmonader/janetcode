//go:build linux

package session

import (
	"errors"
	"os/exec"
	"testing"
)

// A pid file left by a dead background run can name a number the system
// has since given to an unrelated process. That must not block deleting
// the session for ever, while a real janetcode child still does.
func TestInUseIgnoresReusedPid(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "/p", "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	stranger := exec.Command("sleep", "30")
	if err := stranger.Start(); err != nil {
		t.Skip("no sleep binary:", err)
	}
	defer func() { _ = stranger.Process.Kill(); _ = stranger.Wait() }()
	if err := s.WritePID(stranger.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := InUse(dir, s.Meta.ID); err != nil {
		t.Fatalf("a live unrelated process held the session: %v", err)
	}

	child := exec.Command("sleep", "30")
	child.Args[0] = "janetcode-bg"
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	if err := s.WritePID(child.Process.Pid); err != nil {
		t.Fatal(err)
	}
	var live ErrBgLive
	if err := InUse(dir, s.Meta.ID); !errors.As(err, &live) {
		t.Fatalf("a live janetcode child did not hold the session: %v", err)
	}
}
