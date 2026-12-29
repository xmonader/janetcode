//go:build windows

package session

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// processAlive reports whether pid is a running process. One that has
// ended can still be opened while anyone holds a handle to it, so being
// there is not enough: a process is signalled once it has ended.
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED) // someone else's, but there
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err != nil || ev == uint32(windows.WAIT_TIMEOUT)
}

// stopProcess ends pid; Windows has no gentler signal to send.
func stopProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

// isJanetcode: Windows has no cheap way to read another process's command
// line, so a live pid counts as janetcode.
func isJanetcode(pid int) bool { return true }
