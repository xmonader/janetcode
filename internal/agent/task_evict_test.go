package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// task is not a mutating tool, so several calls run in parallel and a
// fork outlives the call that started it. Evicting by age alone could
// take the worktree out from under an editing subagent that was still
// working in it, and drop the only handle Cancel had on a running fork.
func TestEvictionSkipsChildrenThatAreStillRunning(t *testing.T) {
	tk := &Task{}
	for i := 0; i < maxChildren; i++ {
		tk.remember(context.Background(), fmt.Sprintf("task-%d", i), &subagent{agent: &Agent{}, done: i != 0})
	}
	// task-0 is still running; the oldest finished child is task-1.
	tk.remember(context.Background(), "task-new", &subagent{agent: &Agent{}})
	ids := tk.ChildIDs()
	if len(ids) != maxChildren {
		t.Fatalf("children = %v, want %d of them", ids, maxChildren)
	}
	if ids[0] != "task-0" {
		t.Fatalf("children = %v, want the running task-0 kept", ids)
	}
	for _, id := range ids {
		if id == "task-1" {
			t.Fatalf("children = %v, want the oldest finished child evicted", ids)
		}
	}
}

// A background fork's report waits on the child until the parent's next
// model call collects it. Evicting the finished fork before then threw
// the report away, and the parent never learned what the fork did.
func TestEvictionKeepsAForkReportNotYetDelivered(t *testing.T) {
	tk := &Task{}
	tk.remember(context.Background(), "task-0", &subagent{agent: &Agent{}, done: true, fork: true, report: "fork task-0 finished"})
	for i := 1; i < maxChildren; i++ {
		tk.remember(context.Background(), fmt.Sprintf("task-%d", i), &subagent{agent: &Agent{}, done: true})
	}
	tk.remember(context.Background(), "task-new", &subagent{agent: &Agent{}})
	if notes := tk.FinishedForks(); len(notes) != 1 || notes[0] != "fork task-0 finished" {
		t.Fatalf("reports = %v, want the fork's report kept for the parent", notes)
	}
	for _, id := range tk.ChildIDs() {
		if id == "task-1" {
			t.Fatalf("children = %v, want task-1 evicted in the fork's place", tk.ChildIDs())
		}
	}
}

func TestEvictionKeepsEveryoneWhenNobodyHasFinished(t *testing.T) {
	tk := &Task{}
	for i := 0; i < maxChildren+2; i++ {
		tk.remember(context.Background(), fmt.Sprintf("task-%d", i), &subagent{agent: &Agent{}})
	}
	if n := len(tk.ChildIDs()); n != maxChildren+2 {
		t.Fatalf("kept %d children, want all %d: none of them has finished", n, maxChildren+2)
	}
}

// An editing subagent is done before its changes have been read out of its
// worktree. Evicted in between, while it waited for another merge, its
// worktree was removed and the edit was neither merged nor returned.
func TestEvictionWaitsForAFinishedEditToBeCollected(t *testing.T) {
	prov := &occScript{step: func(n int, _ bool) *llm.Response {
		if n == 0 {
			return editCall("c1", "a.go", `return "a"`, `return "A"`)
		}
		return occSay("REPORT: A now says A")
	}}
	root, _, task := occSetup(t, map[string]string{"a.go": occGo}, prov)
	task.mergeMu.Lock() // another subagent's merge is in progress
	out := make(chan string, 1)
	go func() {
		report, err := task.Run(context.Background(), json.RawMessage(`{"description":"change A","prompt":"change A","edit":true}`))
		out <- fmt.Sprint(report, err)
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		kids := task.Children()
		if len(kids) == 1 && kids[0].Done {
			break
		}
		if time.Now().After(deadline) {
			task.mergeMu.Unlock()
			t.Fatal("the subagent never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for i := 0; i < maxChildren; i++ {
		task.remember(context.Background(), fmt.Sprintf("other-%d", i), &subagent{agent: &Agent{}})
	}
	again, err := task.Run(context.Background(), json.RawMessage(`{"prompt":"more","continue":"task-1"}`))
	if err != nil || !strings.Contains(again, "still running") {
		t.Errorf("continue while collecting = %q, %v; want it told to wait", again, err)
	}
	task.mergeMu.Unlock()
	report := <-out
	if got := readFile(t, filepath.Join(root, "a.go")); !strings.Contains(got, `return "A"`) {
		t.Fatalf("the finished edit was lost:\n%s", report)
	}
	// Collected, it can be evicted like any other finished subagent.
	task.remember(context.Background(), "one-more", &subagent{agent: &Agent{}})
	for _, id := range task.ChildIDs() {
		if id == "task-1" {
			t.Fatalf("children = %v, want the collected task-1 evicted", task.ChildIDs())
		}
	}
}
