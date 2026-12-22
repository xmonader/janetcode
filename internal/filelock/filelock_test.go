package filelock

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Two opens of one file stand in for two processes: the lock belongs to
// the open file on every platform.
func TestWaitTakesTurns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	release, err := Wait(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*poll)
	defer cancel()
	if _, err := Wait(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a held lock gave err = %v, want the deadline", err)
	}
	got := make(chan error, 1)
	go func() {
		release, err := Wait(context.Background(), path)
		if err == nil {
			release()
		}
		got <- err
	}()
	release()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the released lock was never taken")
	}
}

func TestWaitReportsAFileItCannotOpen(t *testing.T) {
	if _, err := Wait(context.Background(), filepath.Join(t.TempDir(), "missing", "x.lock")); err == nil {
		t.Fatal("no error for a lock file in a directory that does not exist")
	}
}
