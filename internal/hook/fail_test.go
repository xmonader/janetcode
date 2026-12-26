//go:build !windows

package hook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func blocking(cmd string) Hook { return Hook{Command: cmd, OnFailure: "block"} }

func TestBlockOnFailure(t *testing.T) {
	cases := []struct {
		name, cmd, why string
		timeout        int
	}{
		{name: "crash", cmd: `echo boom >&2; exit 1`, why: "exit 1: boom"},
		{name: "cannot start", cmd: `/nonexistent/policy.sh`, why: "exit 127"},
		{name: "killed", cmd: `kill -9 $$`, why: "exit -1"},
		{name: "timeout", cmd: `sleep 5`, timeout: 1, why: "timed out"},
		{name: "broken json", cmd: `echo '{"reason":"no",'`, why: "not valid JSON"},
		{name: "noise before json", cmd: `echo loading; echo '{"decision":"deny"}'`, why: "not one JSON object"},
		{name: "noise after json", cmd: `echo '{"decision":"deny"} done'`, why: "not one JSON object"},
		{name: "unknown decision", cmd: `echo '{"decision":"Deny"}'`, why: `unknown decision "Deny"`},
		{name: "decision of the wrong type", cmd: `echo '{"decision":false}'`, why: "not one JSON object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := blocking(c.cmd)
			h.Timeout = c.timeout
			for _, ev := range []string{PreTool, PermissionAsk, UserPrompt} {
				r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{ev: {h}}}}
				res := r.Run(context.Background(), Input{Event: ev, Tool: "bash"})
				if !res.Denied || !strings.Contains(res.Reason, c.why) || !strings.Contains(res.Reason, ev+" hook 1 (") {
					t.Fatalf("%s: %+v", ev, res)
				}
				if c.timeout > 0 {
					break // once is enough to wait for
				}
			}
			// The default is unchanged: the same hook is ignored.
			h.OnFailure = ""
			r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {h}}}}
			if res := r.Run(context.Background(), Input{Event: PreTool, Tool: "bash"}); res.Denied {
				t.Fatalf("ignored hook denied: %+v", res)
			}
		})
	}
}

func TestBlockingHookThatAnswersIsNotAFailure(t *testing.T) {
	for _, cmd := range []string{`true`, `echo checked`, `echo '{}'`, `echo '{"decision":"allow"}'`,
		`echo '{"note":"ok"}'`, `echo '{"hookSpecificOutput":{"permissionDecision":"ask"}}'`} {
		r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {blocking(cmd)}}}}
		if res := r.Run(context.Background(), Input{Event: PreTool, Tool: "bash"}); res.Denied {
			t.Errorf("%s: %+v", cmd, res)
		}
	}
}

func TestBlockOnFailureReasonIsRedactedAndBounded(t *testing.T) {
	key := "ghp_" + strings.Repeat("a1B2", 9)
	r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {
		blocking(`printf 'token ` + key + ` refused %04000d' 1 >&2; exit 1`),
	}}}}
	res := r.Run(context.Background(), Input{Event: PreTool, Tool: "bash"})
	if !res.Denied || strings.Contains(res.Reason, key) || !strings.Contains(res.Reason, "[redacted]") || len(res.Reason) > 700 {
		t.Fatalf("reason (%d) = %q", len(res.Reason), res.Reason)
	}
}

// Nothing that stops a guard from being asked may open the gate.
func TestBlockOnFailureWhenTheGuardNeverRuns(t *testing.T) {
	in := Input{Event: PreTool, Tool: "bash", Input: json.RawMessage(`{}`)}
	t.Run("an earlier hook allows", func(t *testing.T) {
		r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {
			{Command: `echo '{"decision":"allow"}'`}, blocking(`exit 1`),
		}}}}
		if res := r.Run(context.Background(), in); !res.Denied || res.Allowed {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("past per_event", func(t *testing.T) {
		r := &Runner{Cwd: t.TempDir(), Config: Config{Limits: Limits{PerEvent: 1}, Hooks: Hooks{PreTool: {
			{Command: `true`}, blocking(`true`),
		}}}}
		if res := r.Run(context.Background(), in); !res.Denied || !strings.Contains(res.Reason, "per_event") {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("bad match", func(t *testing.T) {
		h := blocking(`true`)
		h.Match = "("
		r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {h}}}}
		if res := r.Run(context.Background(), in); !res.Denied {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {{Command: `true`}, blocking(`true`)}}}}
		if res := r.Run(ctx, in); !res.Denied {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("another tool's guard does not apply", func(t *testing.T) {
		h := blocking(`exit 1`)
		h.Match = "^write_file$"
		r := &Runner{Cwd: t.TempDir(), Config: Config{Hooks: Hooks{PreTool: {h}}}}
		if res := r.Run(context.Background(), in); res.Denied {
			t.Fatalf("%+v", res)
		}
	})
}

func TestOnFailureValidation(t *testing.T) {
	for _, ev := range Events {
		err := Config{Hooks: Hooks{ev: {blocking("true")}}}.Validate()
		can := ev == PreTool || ev == PermissionAsk || ev == UserPrompt
		if can != (err == nil) {
			t.Errorf("%s: err = %v", ev, err)
		}
		if !can && !strings.Contains(err.Error(), "cannot block anything") {
			t.Errorf("%s: unclear: %v", ev, err)
		}
	}
	for src, want := range map[string]string{
		`{"pre_tool":[{"command":"x","on_failure":"deny"}]}`:                                  `want "block" or "ignore"`,
		`{"pre_tool":[{"command":"x","onFailure":"block"}]}`:                                  `did you mean "on_failure"`,
		`{"pre_tool":[{"command":"x","on-failure":"block"}]}`:                                 `did you mean "on_failure"`,
		`{"PreToolUse":[{"matcher":"Bash","on_failure":"block","hooks":[{"command":"x"}]}]}`:  "not on the group",
		`{"PreToolUse":[{"matcher":"Bash","hooks":[{"command":"x","onFailure":"block"}]}]}`:   `did you mean "on_failure"`,
		`{"PostToolUse":[{"matcher":"Bash","hooks":[{"command":"x","on_failure":"block"}]}]}`: "cannot block anything",
	} {
		var c Config
		err := json.Unmarshal([]byte(src), &c)
		if err == nil {
			err = c.Validate()
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", src, err, want)
		}
	}
	var c Config
	if err := json.Unmarshal([]byte(`{"PreToolUse":[{"hooks":[{"type":"command","command":"x","on_failure":"block"}]}]}`), &c); err != nil {
		t.Fatal(err)
	}
	if !(&Runner{Config: c}).FailClosed(PreTool) {
		t.Fatal("a group's hook lost on_failure")
	}
}

// The trust a user gave a project file is for its content, on_failure
// included, and a project hook keeps the field.
func TestOnFailureIsPartOfTheProjectHash(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".janetcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	load := func(body string) (Config, string) {
		if err := os.WriteFile(filepath.Join(root, ProjectFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		c, h, err := LoadProject(root)
		if err != nil {
			t.Fatal(err)
		}
		return c, h
	}
	_, open := load(`{"pre_tool":[{"command":"true"}]}`)
	c, closed := load(`{"pre_tool":[{"command":"true","on_failure":"block"}]}`)
	if open == closed {
		t.Fatal("on_failure is not covered by the trust hash")
	}
	merged, _ := MergeScoped(Config{}, c)
	if !(&Runner{Config: merged}).FailClosed(PreTool) {
		t.Fatal("a project hook lost on_failure")
	}
}
