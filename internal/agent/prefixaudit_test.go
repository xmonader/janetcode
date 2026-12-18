package agent

import (
	"context"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An admitted directory is listed in the system prompt with its file
// count. A file the agent creates inside it must not rewrite the prompt
// mid-session: the cached prefix would be re-billed on the next call.
func TestAdmitSystemIsStableWhenAdmittedDirGrows(t *testing.T) {
	a, _, root := admitAgent(t, &fake{}, map[string]string{"pkg/a.go": "package a\n"}, "pkg/")
	before := a.systemPrompt()
	if !strings.Contains(before, "pkg") {
		t.Fatalf("admitted dir missing from prompt:\n%s", before)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "b.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := a.systemPrompt(); after != before {
		t.Fatalf("system prompt changed when an admitted directory gained a file:\nbefore: %q\nafter:  %q", before, after)
	}
}

func bashCall(id string) *llm.Response {
	return toolCall(id, "bash", `{"command":"true"}`)
}

// A note steered into a running turn stays in the history at the index it
// was delivered at: the next request must extend the one that first
// carried it, not drop it and re-add it elsewhere.
func TestSteeredNoteHoldsItsPlaceInLaterRequests(t *testing.T) {
	f := &fake{responses: []*llm.Response{bashCall("c1"), bashCall("c2"), text("done")}}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(tool.Bash{Root: t.TempDir()}), Model: "m", System: "sys", AutoApprove: true}
	steered := false
	emit := func(e Event) {
		if e.Kind == EvToolResult && !steered {
			steered = true
			a.Steer("also mention the date")
		}
	}
	if err := a.Run(context.Background(), "go", emit); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 3 {
		t.Fatalf("%d requests, want 3", len(f.requests))
	}
	has := func(r llm.Request) bool {
		for _, m := range r.Messages {
			for _, b := range m.Blocks {
				if b.Type == llm.BlockText && strings.Contains(b.Text, "also mention the date") {
					return true
				}
			}
		}
		return false
	}
	if !has(f.requests[1]) || !has(f.requests[2]) {
		t.Fatal("the steered note is missing from a request after its delivery")
	}
	for i := 1; i < len(f.requests); i++ {
		prev, cur := f.requests[i-1].Messages, f.requests[i].Messages
		for j := range prev {
			if hashMessage(cur[j]) != hashMessage(prev[j]) {
				t.Fatalf("request %d rewrote message %d", i+1, j)
			}
		}
		if requestPrefix(f.requests[i]) != requestPrefix(f.requests[0]) {
			t.Fatalf("request %d changed the system prompt or tool array", i+1)
		}
	}
}

// Loading a deferred tool mid-turn adds its schema, but only after the
// tools already in the array, which keep their order and bytes.
func TestToolActivationOnlyAppendsToTheArray(t *testing.T) {
	root := t.TempDir()
	reg := tool.NewRegistry(tool.Bash{Root: root}, tool.ReadFile{Root: root})
	reg.AddDeferred(tool.WriteFile{Root: root})
	reg.AddDeferred(tool.Glob{Root: root})
	before := requestPrefixOf(reg)
	if !reg.Activate("write_file") || !reg.Activate("glob") {
		t.Fatal("activation refused")
	}
	after := reg.Defs()
	if len(after) != len(before)+2 {
		t.Fatalf("%d tools after activation, want %d", len(after), len(before)+2)
	}
	for i, d := range before {
		if d.Name != after[i].Name || d.Description != after[i].Description || string(d.InputSchema) != string(after[i].InputSchema) {
			t.Fatalf("activation rewrote tool %d (%s)", i, d.Name)
		}
	}
	if after[len(after)-2].Name != "write_file" || after[len(after)-1].Name != "glob" {
		t.Fatalf("activated tools not appended in load order: %s, %s", after[len(after)-2].Name, after[len(after)-1].Name)
	}
}

func requestPrefixOf(reg *tool.Registry) []llm.ToolDef { return reg.Defs() }
