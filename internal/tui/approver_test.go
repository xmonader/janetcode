package tui

import (
	"context"
	"encoding/json"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/tool"
)

// inert is a bash tool that runs nothing.
type inert struct{}

func (inert) Name() string                                         { return "bash" }
func (inert) Description() string                                  { return "stub" }
func (inert) Schema() json.RawMessage                              { return tool.Bash{}.Schema() }
func (inert) Mutating() bool                                       { return true }
func (inert) Run(context.Context, json.RawMessage) (string, error) { return "ok", nil }

type countingJudge struct{ n atomic.Int32 }

func (*countingJudge) Name() string { return "judge" }
func (j *countingJudge) Stream(context.Context, llm.Request, func(llm.Event)) (*llm.Response, error) {
	j.n.Add(1)
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, `{"risk":"low","why":"tests"}`), StopReason: llm.StopEndTurn}, nil
}

// A prompt typed at the composer may use the approver model; a turn a
// command wrote may not.
func TestApproverOnlyForPromptsTypedByHand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the approver is off on windows")
	}
	call := &llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "c", Name: "bash", Input: json.RawMessage(`{"command":"go test ./..."}`)}}}, StopReason: llm.StopToolUse}
	done := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	h := newHarness(t, call, done, call, done)
	judge := &countingJudge{}
	ag := h.m.opts.Agent
	ag.Tools = tool.NewRegistry(inert{})
	ag.AutoMode = true
	ag.Route = func(model string) (llm.Provider, string, error) { return judge, model, nil }
	ag.SetApproverModel("cheap-judge")

	h.typed("run the tests")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if judge.n.Load() != 1 || h.m.pending != nil {
		t.Fatalf("typed: judged %d, pending %v", judge.n.Load(), h.m.pending != nil)
	}

	h.m.custom["/hello"] = prompt.Custom{Name: "hello", Body: "say hi"}
	h.typed("/hello")
	h.enter()
	h.pump(func() bool { return h.m.pending != nil })
	if judge.n.Load() != 1 {
		t.Errorf("a command's prompt: judged %d", judge.n.Load())
	}
}
