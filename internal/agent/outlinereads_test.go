package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func outlineAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("package long\n")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "func F%d() {\n", i)
		b.WriteString(strings.Repeat("\tprintln(\"a line of the body of the function\")\n", 50))
		b.WriteString("}\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Root: dir, Tools: tool.NewRegistry(tool.ReadFile{Root: dir, Seen: &tool.Seen{}}), AutoApprove: true}
	return a, dir
}

func outlinedCall(t *testing.T, a *Agent, nested bool) bool {
	t.Helper()
	u := llm.Block{Type: llm.BlockToolUse, ID: "1", Name: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)}
	res, isErr, _, err := a.executeToolResult(context.Background(), u, func(Event) {}, nested)
	if err != nil || isErr {
		t.Fatal(res.Text, err)
	}
	_, ok := tool.OutlinedLines(res.Text)
	return ok
}

func TestOutlineReadsOffByDefault(t *testing.T) {
	a, _ := outlineAgent(t)
	if outlinedCall(t, a, false) {
		t.Fatal("outlined with outline_reads off")
	}
	a.SetOutlineReads(true)
	if !outlinedCall(t, a, false) {
		t.Fatal("not outlined with outline_reads on")
	}
}

func TestOutlineReadsSkipsScripts(t *testing.T) {
	a, _ := outlineAgent(t)
	a.SetOutlineReads(true)
	if outlinedCall(t, a, true) {
		t.Fatal("a script's read was outlined")
	}
}

func TestOutlineReadsSkipsNamedFiles(t *testing.T) {
	a, dir := outlineAgent(t)
	a.SetOutlineReads(true)
	for _, path := range []string{"a.go", filepath.Join(dir, "a.go")} {
		a.Messages = []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText,
			Text: "look at @a.go\n\n<attached path=" + fmt.Sprintf("%q", path) + ">\nx\n</attached>"}}}}
		if outlinedCall(t, a, false) {
			t.Fatalf("a file attached as %s was outlined", path)
		}
	}
}

// The second identical read returns the text and must not be answered
// with the "unchanged" stub, nor may a repeated outline.
func TestOutlineNotDeduped(t *testing.T) {
	a, _ := outlineAgent(t)
	use := llm.Block{Type: llm.BlockToolUse, ID: "1", Name: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)}
	out := tool.OutlineMarker + "long file, 521 lines.]"
	msgs := []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "1", Text: out}}}}
	for range 2 {
		results := []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "1", Text: out}}
		if n := a.dedupReads(msgs, []llm.Block{use}, results); n != 0 || results[0].Text != out {
			t.Fatalf("outline replaced: %q", results[0].Text)
		}
	}
}

// An edit that misses after only an outline gets the content, as for a
// file that was never read.
func TestOutlineEditMissIsAsUnread(t *testing.T) {
	a, dir := outlineAgent(t)
	a.Tools.Add(tool.EditFile{Root: dir, Seen: &tool.Seen{}})
	a.SetOutlineReads(true)
	if !outlinedCall(t, a, false) {
		t.Fatal("not outlined")
	}
	u := llm.Block{Type: llm.BlockToolUse, ID: "2", Name: "edit_file", Input: json.RawMessage(`{"path":"a.go","old_string":"nothing like this","new_string":"x"}`)}
	res, _, _, err := a.executeToolResult(context.Background(), u, func(Event) {}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "without reading it first") {
		t.Fatalf("the outline counted as a read:\n%.600s", res.Text)
	}
}
