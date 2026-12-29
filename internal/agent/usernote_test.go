package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// noteAgent waits on a background job that outlives the test. during runs
// once the wait has started.
func noteAgent(t *testing.T, during func(*Agent)) (string, *Agent, *fake) {
	t.Helper()
	root := t.TempDir() // before the cleanup, so it goes after the job in it
	jobs := &tool.Jobs{}
	t.Cleanup(jobs.KillAll)
	job, err := jobs.Start(root, "sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]any{"action": "wait", "id": job.ID, "timeout_ms": 2000})
	f := &fake{responses: []*llm.Response{toolCall("t1", "job", string(in)), text("done")}}
	a, _ := newAgent(t, f, nil)
	a.Jobs = jobs
	a.Tools = tool.NewRegistry(tool.JobTool{Jobs: jobs, Root: root})
	var result string
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.Run(ctx, "go", func(ev Event) {
		switch ev.Kind {
		case EvToolStart:
			go during(a)
		case EvToolResult:
			result = ev.Output
		}
	}); err != nil {
		t.Fatal(err)
	}
	return result, a, f
}

// The user's note ends the wait and is in the next request.
func TestUserSteerEndsJobWait(t *testing.T) {
	result, a, _ := noteAgent(t, func(a *Agent) { a.Steer("look at the other test") })
	if !strings.Contains(result, "still running; the user sent a message") {
		t.Fatalf("wait result = %q", result)
	}
	var sent []string
	for _, m := range a.Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockText {
				sent = append(sent, b.Text)
			}
		}
	}
	if !strings.Contains(strings.Join(sent, "\n"), "look at the other test") {
		t.Fatalf("the note was not delivered: %q", sent)
	}
	// Taken, so the next wait blocks again.
	select {
	case <-a.userNoted():
		t.Fatal("a delivered note still ends waits")
	default:
	}
}

// What the harness or a parent agent says does not end a wait.
func TestOtherNotesDoNotEndJobWait(t *testing.T) {
	result, _, _ := noteAgent(t, func(a *Agent) {
		a.Relay("from the parent")
		a.Interject("also from the parent")
		a.queueHarness("a project rule")
	})
	if !strings.Contains(result, "[still running after") {
		t.Fatalf("wait result = %q", result)
	}
}
