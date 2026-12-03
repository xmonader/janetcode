//go:build windows

package session

import "os"

// processAlive reports whether pid is a running process: on Windows,
// FindProcess opens a handle and fails when there is no such process.
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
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
