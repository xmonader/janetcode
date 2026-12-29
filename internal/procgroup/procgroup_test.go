package procgroup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The process that writes is a grandchild whose parent has replaced itself,
// which on Windows leaves no chain of parents to it.
func TestCancelStopsWhatTheCommandStarted(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", `sh -c 'while :; do echo x >> beat; sleep 0.1; done' & exec sleep 30`)
	cmd.Dir = dir
	KillOnCancel(cmd)
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	beat := filepath.Join(dir, "beat")
	size := func() int64 {
		fi, err := os.Stat(beat)
		if err != nil {
			return 0
		}
		return fi.Size()
	}
	for end := time.Now().Add(20 * time.Second); size() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the command never started writing")
		}
	}
	cancel()
	_ = cmd.Wait()
	time.Sleep(200 * time.Millisecond)
	was := size()
	time.Sleep(500 * time.Millisecond)
	if now := size(); now != was {
		t.Fatalf("still writing after the cancel: %d bytes, then %d", was, now)
	}
}
