//go:build !windows

package session

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

// processAlive reports whether pid is a running process. EPERM means it
// exists but belongs to someone else, which still counts.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// stopProcess asks pid to end (SIGTERM, which the background run turns
// into a clean stop).
func stopProcess(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// isJanetcode reports whether pid, known to be alive, is a janetcode
// process, so a pid the system handed to something else after the run
// died does not hold a session for ever. Where that cannot be told (no
// /proc, or its entry cannot be read) it says yes, which is the old
// behaviour: a stranger is only ever ruled out on evidence.
func isJanetcode(pid int) bool {
	if pid == os.Getpid() || runtime.GOOS != "linux" {
		return true
	}
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(cmdline) == 0 {
		return true
	}
	if bytes.Contains(cmdline, []byte("janetcode")) {
		return true
	}
	// A renamed binary: the same program as this one.
	self, err := os.Executable()
	if err != nil {
		return true
	}
	exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return true
	}
	return filepath.Base(exe) == filepath.Base(self)
}
