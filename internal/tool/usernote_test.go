package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A wait ends on the user's note, whether it was there before or arrives
// during it, and leaves the job running.
func TestJobWaitEndsOnUserNote(t *testing.T) {
	jobs := &Jobs{}
	defer jobs.KillAll()
	job, err := jobs.Start(t.TempDir(), "sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	wait := func(noted <-chan struct{}) string {
		ctx, cancel := context.WithTimeout(WithUserNote(context.Background(), noted), 20*time.Second)
		defer cancel()
		in, _ := json.Marshal(map[string]any{"action": "wait", "id": job.ID})
		out, err := JobTool{Jobs: jobs}.Run(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	already := make(chan struct{})
	close(already)
	later := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(later)
	}()
	for _, noted := range []<-chan struct{}{already, later} {
		if out := wait(noted); !strings.Contains(out, "still running; the user sent a message") {
			t.Fatalf("wait = %q", out)
		}
	}
	if j, _ := jobs.Get(job.ID); j.Done || j.Killed {
		t.Fatalf("the job was touched: %+v", j)
	}
}
