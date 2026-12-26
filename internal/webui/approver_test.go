package webui

import (
	"context"
	"encoding/json"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// inert is a bash tool that runs nothing.
type inert struct{}

func (inert) Name() string                                         { return "bash" }
func (inert) Description() string                                  { return "stub" }
func (inert) Schema() json.RawMessage                              { return tool.Bash{}.Schema() }
func (inert) Mutating() bool                                       { return true }
func (inert) Run(context.Context, json.RawMessage) (string, error) { return "ok", nil }

type countingApprover struct{ n atomic.Int32 }

func (c *countingApprover) Approve(context.Context, agent.ToolCall) (agent.Decision, error) {
	c.n.Add(1)
	return agent.Deny, nil
}

// The owner's typed prompt may use the approver model; a guest's text and
// a turn the harness started may not.
func TestApproverOnlyForTheOwnersTypedPrompts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the approver is off on windows")
	}
	call := &llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "c", Name: "bash", Input: json.RawMessage(`{"command":"go test ./..."}`)}}}, StopReason: llm.StopToolUse}
	done := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	root := t.TempDir()
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	judge := &scripted{responses: []*llm.Response{{Message: llm.TextMessage(llm.RoleAssistant, `{"risk":"low","why":"tests"}`), StopReason: llm.StopEndTurn}}}
	ag := &agent.Agent{Provider: &scripted{responses: []*llm.Response{call, done, call, done, call, done}},
		Tools: tool.NewRegistry(inert{}), Model: "m", Log: sess, Root: root}
	ag.AutoMode = true
	ag.Route = func(model string) (llm.Provider, string, error) { return judge, model, nil }
	ag.SetApproverModel("cheap-judge")
	s := newServer(context.Background(), Options{Agent: ag, Session: sess, Provider: "fake", Cwd: root, Version: "test"})
	user := &countingApprover{}
	ag.Approver = user

	idle := func() {
		t.Helper()
		for range 500 {
			s.mu.Lock()
			running := s.running
			s.mu.Unlock()
			if !running {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the turn did not end")
	}
	if err := s.submit("run the tests"); err != nil {
		t.Fatal(err)
	}
	idle()
	if user.n.Load() != 0 {
		t.Fatalf("typed: the user was asked %d time(s)", user.n.Load())
	}
	if err := s.submitPlain("a guest's words"); err != nil {
		t.Fatal(err)
	}
	idle()
	s.startHarnessTurn("loop prompt")
	idle()
	if user.n.Load() != 2 || len(judge.responses) != 0 {
		t.Errorf("asked %d, judge replies left %d", user.n.Load(), len(judge.responses))
	}
}
