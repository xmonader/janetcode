//go:build !windows

package filelock

import (
	"errors"
	"os"
	"syscall"
)

// Try takes an exclusive, non-blocking lock on f. ok is false when
// another process holds it; err is set when the filesystem cannot lock.
func Try(f *os.File) (ok bool, err error) {
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

// Unlock gives the lock back; closing f does too.
func Unlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
