package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/tool"
)

// hookAgent runs one bash command with a saved rule that covers it, and
// reports what the approver was shown. The approver denies, so nothing
// ever runs a hook-skipping command.
func hookAgent(t *testing.T, seen *[]ToolCall, command, rule string) *Agent {
	t.Helper()
	in, _ := json.Marshal(map[string]string{"command": command})
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "bash", string(in)),
		text("done"),
	}}
	a, root := newAgent(t, f, asks(seen))
	a.Root = root
	a.Protected = perm.NewProtected(nil)
	a.Tools = tool.NewRegistry(tool.Bash{Root: root})
	r, err := perm.Parse(rule)
	if err != nil {
		t.Fatal(err)
	}
	a.Rules = perm.Rules{Allow: []perm.Rule{r}}
	return a
}

// A saved rule covers the command it was saved for, not the same command
// with its hooks switched off.
func TestSkippingHooksAsksDespiteAllowRule(t *testing.T) {
	var seen []ToolCall
	a := hookAgent(t, &seen, "git commit --no-verify -m x", "bash(git commit *)")
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("approver asked %d times, want once", len(seen))
	}
}

// The same under every mode, with a session allowance, and for a user who
// is not there; Allow all waives it, as it does a protected write.
func TestSkippingHooksAcrossModes(t *testing.T) {
	const cmd = "git commit -nm x"
	run := func(set func(*Agent)) ([]ToolCall, string) {
		var seen []ToolCall
		a := hookAgent(t, &seen, cmd, "bash(git commit *)")
		set(a)
		var result string
		if err := a.Run(context.Background(), "go", func(ev Event) {
			if ev.Kind == EvToolResult {
				result = ev.Output
			}
		}); err != nil {
			t.Fatal(err)
		}
		return seen, result
	}
	for name, set := range map[string]func(*Agent){
		"auto":    func(a *Agent) { a.AutoMode = true },
		"edits":   func(a *Agent) { a.AutoEdits = true },
		"session": func(a *Agent) { a.allowSession("bash") },
	} {
		seen, _ := run(set)
		if len(seen) != 1 || !strings.Contains(seen[0].Warning, "skips git hooks: git commit -n") {
			t.Errorf("%s: asked %v, want once, saying why", name, seen)
		} else if why := seen[0].Explain(); !strings.Contains(why, "the command skips git hooks") {
			t.Errorf("%s: explanation %q", name, why)
		}
	}
	if seen, _ := run(func(a *Agent) { a.AutoApprove = true }); len(seen) != 0 {
		t.Errorf("Allow all asked %d times", len(seen))
	}
	if _, result := run(func(a *Agent) { a.Approver = nil }); !strings.Contains(result, "skips git hooks") {
		t.Errorf("headless: %q, want a refusal that says why", result)
	}
}
