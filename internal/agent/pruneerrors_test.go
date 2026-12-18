package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func pruneErrAgent(off map[string]bool) *Agent {
	root := ""
	reg := tool.NewRegistry(tool.ReadFile{Root: root}, tool.Bash{Root: root})
	use := func(id, name, input string) llm.Message {
		return llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input)}}}
	}
	boom := "cannot find package xyz in any of the vendor directories\n" + strings.Repeat("stack frame\n", 2000)
	a := &Agent{Provider: &fake{}, Tools: reg, Off: off, Messages: []llm.Message{
		llm.TextMessage(llm.RoleUser, "go"),
		use("1", "bash", `{"command":"go build ./..."}`), llm.ToolResultMessage(llm.ToolResult("1", boom, true)),
		use("2", "bash", `{"command":"ls"}`), llm.ToolResultMessage(llm.ToolResult("2", strings.Repeat("file\n", 800), false)),
		llm.TextMessage(llm.RoleAssistant, "done"),
		llm.TextMessage(llm.RoleUser, "next"),
	}}
	for i := 0; i < 4; i++ {
		a.Messages = append(a.Messages, llm.TextMessage(llm.RoleUser, "go on"), llm.TextMessage(llm.RoleAssistant, "working"))
	}
	return a
}

func TestPruneKeepsTheStartOfAnError(t *testing.T) {
	a := pruneErrAgent(nil)
	if a.pruneTo(a.EstimateTokens()-2_000) == 0 {
		t.Fatal("nothing pruned")
	}
	got, ok := a.Messages[2].Blocks[0].Text, a.Messages[4].Blocks[0].Text
	if !strings.Contains(got, "error began: cannot find package xyz") || len(got) > 600 {
		t.Fatalf("error placeholder: %q", got)
	}
	if strings.Contains(ok, "error began") {
		t.Fatalf("a successful result must stay a bare stub: %q", ok)
	}
}

func TestPruneErrorsSwitchedOff(t *testing.T) {
	a := pruneErrAgent(map[string]bool{"pruneerrors": true})
	a.pruneTo(a.EstimateTokens() - 2_000)
	if got := a.Messages[2].Blocks[0].Text; strings.Contains(got, "error began") {
		t.Fatalf("switched off, still kept: %q", got)
	}
}
