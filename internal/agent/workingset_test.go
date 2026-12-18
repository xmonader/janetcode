package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func wsHistory(calls ...llm.Block) []llm.Message {
	msgs := []llm.Message{llm.TextMessage(llm.RoleUser, strings.Repeat("please look into the parser ", 80))}
	for _, c := range calls {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{c}},
			llm.ToolResultMessage(llm.ToolResult(c.ID, "1\told content", false)))
	}
	for i := 0; i < 4; i++ {
		msgs = append(msgs, llm.TextMessage(llm.RoleUser, "go on"), llm.TextMessage(llm.RoleAssistant, "working"))
	}
	return msgs
}

func wsUse(id, name, path string) llm.Block {
	return llm.Block{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(`{"path":"` + path + `"}`)}
}

func compactWS(t *testing.T, root string, off map[string]bool, msgs []llm.Message) string {
	t.Helper()
	f := &fake{responses: []*llm.Response{text(`{"facts":["done"]}`)}}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m", Root: root, Messages: msgs, Off: off}
	if err := a.ForceCompact(context.Background(), func(Event) {}); err != nil {
		t.Fatal(err)
	}
	return a.Messages[0].Text()
}

func TestWorkingSetPutsBackUnchangedReads(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n\nfunc A() {}\n"), 0o644)
	os.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644)
	os.WriteFile(filepath.Join(root, "c.go"), []byte("package c\n"), 0o644)
	msgs := wsHistory(wsUse("1", "read_file", "a.go"), wsUse("2", "read_file", "b.go"), wsUse("3", "read_file", "c.go"), wsUse("4", "edit_file", "b.go"))
	note := compactWS(t, root, nil, msgs)
	if !strings.Contains(note, "--- a.go ---") || !strings.Contains(note, "3\tfunc A() {}") {
		t.Fatalf("a.go content missing:\n%s", note)
	}
	if !strings.Contains(note, "--- c.go ---") {
		t.Fatalf("c.go missing:\n%s", note)
	}
	if strings.Contains(note, "--- b.go") {
		t.Fatalf("b.go was changed after its read and must not come back:\n%s", note)
	}
	if strings.Index(note, "--- c.go") > strings.Index(note, "--- a.go") {
		t.Fatalf("newest read must come first")
	}
	// Off: nothing is put back.
	if off := compactWS(t, root, map[string]bool{"workingset": true}, wsHistory(wsUse("1", "read_file", "a.go"))); strings.Contains(off, "--- a.go") {
		t.Fatalf("switched off still put a file back:\n%s", off)
	}
}

func TestWorkingSetStubsFilesOverBudgetWithOutline(t *testing.T) {
	root := t.TempDir()
	var sb strings.Builder
	sb.WriteString("package big\n\nfunc Target() {}\n")
	for sb.Len() < workingSetTokens*5 {
		sb.WriteString("// filler filler filler filler filler filler\n")
	}
	os.WriteFile(filepath.Join(root, "big.go"), []byte(sb.String()), 0o644)
	note := compactWS(t, root, nil, wsHistory(wsUse("1", "read_file", "big.go")))
	if !strings.Contains(note, "--- big.go (not included) ---") || !strings.Contains(note, "func Target") || strings.Contains(note, "filler filler filler filler filler filler\n3") {
		t.Fatalf("want a stub with an outline:\n%s", note[:min(len(note), 1500)])
	}
	if strings.Count(note, "big.go") != 1 && !strings.Contains(note, "big.go (not") {
		t.Fatalf("path listed twice:\n%s", note)
	}
}

func TestWorkingSetNotDuplicatedInTouchedNote(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644)
	os.WriteFile(filepath.Join(root, "gone.go"), []byte("x"), 0o644)
	os.Remove(filepath.Join(root, "gone.go"))
	note := compactWS(t, root, nil, wsHistory(wsUse("1", "read_file", "a.go"), wsUse("2", "read_file", "gone.go")))
	if strings.Contains(note, "Already read") && strings.Contains(strings.SplitN(note, "Already read", 2)[1], "a.go") {
		t.Fatalf("a.go listed in both places:\n%s", note)
	}
}
