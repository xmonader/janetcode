package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// Live output is for the screen: a front-end that asks gets it, and the
// history, the session log and the debug trace are what they were.
func TestLiveOutputIsOnlyAnEvent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	run := func(live bool) (updates []string, history, logged, trace string) {
		root := t.TempDir()
		sess, err := session.New(t.TempDir(), root, "fake", "m")
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]string{"command": "echo tick; sleep 1.2; echo tock"})
		f := &fake{responses: []*llm.Response{
			{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: "bash", Input: input}}}, StopReason: llm.StopToolUse},
			text("done"),
		}}
		var debug strings.Builder
		a := &Agent{Provider: f, Tools: tool.NewRegistry(tool.Bash{Root: root}), Model: "m", Root: root, Log: sess, Debug: &debug, LiveOutput: live}
		a.AutoApprove = true
		if err := a.Run(context.Background(), "go", func(e Event) {
			if e.Kind == EvToolOutput {
				if e.Call == nil || e.Call.ID != "c1" {
					t.Errorf("update names no call: %+v", e)
				}
				updates = append(updates, e.Text)
			}
		}); err != nil {
			t.Fatal(err)
		}
		h, _ := json.Marshal(a.Messages)
		for _, e := range sess.Events() {
			logged += e.Type + "|" + e.Name + "|" + e.Output + "\n"
		}
		return updates, string(h), logged, debug.String()
	}
	off, history, logged, _ := run(false)
	if len(off) != 0 {
		t.Fatalf("updates without asking: %q", off)
	}
	on, liveHistory, liveLogged, trace := run(true)
	if len(on) == 0 || on[0] != "tick" {
		t.Fatalf("updates %q", on)
	}
	if history != liveHistory {
		t.Errorf("history changed:\n%s\n%s", history, liveHistory)
	}
	if logged != liveLogged {
		t.Errorf("session log changed:\n%s\n%s", logged, liveLogged)
	}
	if strings.Contains(trace, string(EvToolOutput)) {
		t.Errorf("trace records live output")
	}
}
