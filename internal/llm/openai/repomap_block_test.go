package openai

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The repository map is a separate Synthetic block after the typed text;
// the encoded single-string content keeps both, on separate lines.
func TestBuildRequestKeepsRepositoryMapAfterPrompt(t *testing.T) {
	w, err := buildRequest(llm.Request{Model: "m", Messages: []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "continue"},
			{Type: llm.BlockText, Text: "[repository map: 2 source files]\nsrc/a.go: A", Synthetic: true},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := w.Messages[len(w.Messages)-1].Content.(string)
	want := "continue\n\n[repository map: 2 source files]\nsrc/a.go: A"
	if got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}
