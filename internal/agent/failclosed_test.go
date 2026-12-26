//go:build !windows

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func brokenGuard(root, event string) *hook.Runner {
	return &hook.Runner{Cwd: root, Config: hook.Config{Hooks: hook.Hooks{
		event: {{Command: "exit 3", OnFailure: "block"}},
	}}}
}

func TestBrokenGuardBlocksToolCallsDirectAndNested(t *testing.T) {
	for _, event := range []string{hook.PreTool, hook.PermissionAsk} {
		runs := 0
		a, root := newAgent(t, &fake{}, nil)
		a.Tools = tool.NewRegistry(actionTool{&runs})
		a.AutoApprove = event == hook.PreTool
		a.Hooks = brokenGuard(root, event)
		u := llm.Block{ID: "a", Name: "action", Input: json.RawMessage(`{"action":"write"}`)}
		out, _, failed, _ := a.execute(context.Background(), u, func(Event) {})
		if runs != 0 || !failed || !strings.Contains(out, "failed and is set to block on failure") {
			t.Fatalf("%s: runs=%d failed=%v out=%q", event, runs, failed, out)
		}
		if event == hook.PreTool {
			out, failed, _ = a.runNested(context.Background(), u.ID, u.Name, u.Input)
			if runs != 0 || !failed || !strings.Contains(out, "block on failure") {
				t.Fatalf("nested: runs=%d failed=%v out=%q", runs, failed, out)
			}
		}
	}
}

func TestBrokenGuardBlocksThePrompt(t *testing.T) {
	a, root := newAgent(t, &fake{}, nil)
	a.Hooks = brokenGuard(root, hook.UserPrompt)
	err := a.Run(context.Background(), "hello", nil)
	var blocked *ErrPromptBlocked
	if !errors.As(err, &blocked) || !strings.Contains(blocked.Reason, "user_prompt hook 1 (exit 3)") {
		t.Fatalf("err = %v", err)
	}
	if len(a.Messages) != 0 {
		t.Fatalf("the blocked prompt was recorded: %+v", a.Messages)
	}
}

func TestBrokenGuardDropsSteeringNotes(t *testing.T) {
	a, root := newAgent(t, &fake{}, nil)
	a.Hooks = brokenGuard(root, hook.UserPrompt)
	var notices []string
	a.Steer("slip this past")
	a.deliverSteering(context.Background(), func(e Event) { notices = append(notices, e.Text) })
	if len(a.Messages) != 0 || !strings.Contains(strings.Join(notices, "\n"), "steering note not sent") {
		t.Fatalf("messages=%+v notices=%q", a.Messages, notices)
	}
	// Without a blocking hook steering is not put to the hooks.
	a.Hooks = &hook.Runner{Cwd: root, Config: hook.Config{Hooks: hook.Hooks{hook.UserPrompt: {{Command: "exit 2"}}}}}
	a.Steer("as before")
	a.deliverSteering(context.Background(), func(Event) {})
	if len(a.Messages) != 1 {
		t.Fatalf("messages = %+v", a.Messages)
	}
}
