// Package filelock is the OS lock janetcode's processes use to take turns
// on a file: flock on unix, LockFileEx on Windows. The kernel drops the
// lock when its process dies, however it dies, so a crash never leaves one
// behind.
package filelock

import (
	"context"
	"os"
	"time"
)

// poll is how often Wait looks again at a lock someone else holds.
const poll = 25 * time.Millisecond

// Wait takes the exclusive lock on the file at path, created if missing,
// waiting for it until ctx ends. The file itself stays after release:
// removing it would let one process lock the old file while another locks
// a new one. An error means the lock is not held; a caller whose work is
// better done unlocked than not at all may carry on.
func Wait(ctx context.Context, path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		ok, err := Try(f)
		if ok {
			return func() { Unlock(f); f.Close() }, nil
		}
		if err == nil {
			select {
			case <-time.After(poll):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		f.Close()
		return nil, err
	}
}
