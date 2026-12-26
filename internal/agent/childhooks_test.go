//go:build !windows

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
)

// A command a hook forbids must not run because the job was delegated.
func TestAForkIsHeldToTheGuardHooks(t *testing.T) {
	for name, guard := range map[string]hook.Hook{
		"refuses": {Command: "echo no >&2; exit 2"},
		"broken":  {Command: "exit 7", OnFailure: "block"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{responses: []*llm.Response{toolCall("c1", "write_file", `{"path":"x.txt","content":"x"}`), text("done")}}
			a, root := newAgent(t, f, nil)
			a.AutoApprove = true
			a.Hooks = &hook.Runner{Cwd: root, Config: hook.Config{Hooks: hook.Hooks{hook.PreTool: {guard}}}}
			fork, err := (&Task{Parent: a}).forkChild()
			if err != nil {
				t.Fatal(err)
			}
			if err := fork.Run(context.Background(), "write it", func(Event) {}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "x.txt")); err == nil {
				t.Fatal("the fork wrote the file past the hook")
			}
			if got := wireText(fork.Messages); !strings.Contains(got, "Blocked by a hook") {
				t.Fatalf("the fork was not told why: %s", got)
			}
		})
	}
}

// Only hooks that can refuse are passed on, and their allow is not.
func TestChildrenGetGuardsAndNotAllows(t *testing.T) {
	a, root := newAgent(t, &fake{}, nil)
	a.Hooks = &hook.Runner{Cwd: root, Config: hook.Config{Hooks: hook.Hooks{
		hook.PreTool: {{Command: `echo '{"decision":"allow"}'`}},
		hook.Stop:    {{Command: "exit 2"}},
	}}}
	in := hook.Input{Event: hook.PreTool, Tool: "bash"}
	if !a.Hooks.Run(context.Background(), in).Allowed {
		t.Fatal("the session's own hook does not allow: the test proves nothing")
	}
	task := &Task{Parent: a}
	reader, err := task.child(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := task.forkChild()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*Agent{"reader": reader, "fork": fork} {
		if !c.Hooks.Has(hook.PreTool) || c.Hooks.Has(hook.Stop) {
			t.Errorf("%s: wrong hooks passed on", name)
		}
		if c.Hooks.Run(context.Background(), in).Allowed {
			t.Errorf("%s: a hook's allow was passed on", name)
		}
	}
}

// A prompt a hook refuses is refused in a side conversation too.
func TestASidePromptIsHeldToTheHooks(t *testing.T) {
	f := &fake{responses: []*llm.Response{text("side answer")}}
	a, root := newAgent(t, f, nil)
	a.Hooks = &hook.Runner{Cwd: root, Config: hook.Config{Hooks: hook.Hooks{hook.UserPrompt: {{Command: "echo no >&2; exit 2"}}}}}
	side, err := a.OpenSide()
	if err != nil {
		t.Fatal(err)
	}
	var blocked *ErrPromptBlocked
	if err := side.Ask(context.Background(), []llm.Block{{Type: llm.BlockText, Text: "q"}}, func(Event) {}); !errors.As(err, &blocked) || len(f.requests) != 0 {
		t.Fatalf("err %v, %d requests sent", err, len(f.requests))
	}
}

func wireText(msgs []llm.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		for _, b := range m.Blocks {
			sb.WriteString(b.Text + "\n")
		}
	}
	return sb.String()
}
