package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// flakyWriter is a mutating tool that fails after it may have written.
type flakyWriter struct{}

func (flakyWriter) Name() string            { return "flaky_write" }
func (flakyWriter) Description() string     { return "flaky" }
func (flakyWriter) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (flakyWriter) Mutating() bool          { return true }
func (flakyWriter) Run(context.Context, json.RawMessage) (string, error) {
	return "", errors.New("disk full midway")
}

// A refusal that fails before touching anything must not tell the model to
// inspect for partial changes; a mutating failure that may have written
// something still must.
func TestPartialChangeNoticeOnlyWhereChangesArePossible(t *testing.T) {
	const notice = "may have made partial changes"
	f := &fake{responses: []*llm.Response{
		toolCall("1", "edit_file", `{"path":"a.txt","old_string":"alpha","new_string":"alpha"}`),
		toolCall("2", "edit_file", `{"path":"a.txt","old_string":"","new_string":"x"}`),
		toolCall("3", "flaky_write", `{}`),
		text("done"),
	}}
	a, root := newAgent(t, f, ApproverFunc(func(context.Context, ToolCall) (Decision, error) { return Allow, nil }))
	a.Tools.Add(tool.EditFile{Root: root})
	a.Tools.Add(flakyWriter{})
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	result := func(i int) string { return a.Messages[i].Blocks[0].Text }
	if r := result(2); !strings.HasPrefix(r, "Error:") || strings.Contains(r, notice) {
		t.Fatalf("identical edit: %q", r)
	}
	if r := result(4); !strings.HasPrefix(r, "Error:") || strings.Contains(r, notice) {
		t.Fatalf("edit with no location: %q", r)
	}
	if r := result(6); !strings.Contains(r, "disk full") || !strings.Contains(r, notice) {
		t.Fatalf("mid-way failure: %q", r)
	}
}
