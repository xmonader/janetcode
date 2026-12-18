package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func lastSecretToolResult(a *Agent) string {
	var out string
	for _, m := range a.Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				out = b.Text
			}
		}
	}
	return out
}

// Reading a file shows the key as a numbered placeholder; a write that
// copies it back must leave the real key in the file.
func TestReadThenWriteKeepsRealSecret(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3d", 9)
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "read_file", `{"path":"c.env"}`),
		toolCall("t2", "write_file", `{"path":"c.env","content":"TOKEN=[redacted:1]\nPORT=2\n"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, &seesApprover{})
	a.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, tool.WriteFile{Root: root})
	p := filepath.Join(root, "c.env")
	os.WriteFile(p, []byte("TOKEN="+key+"\nPORT=1\n"), 0o644)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "TOKEN="+key+"\nPORT=2\n" {
		t.Fatalf("file = %q", got)
	}
	for _, m := range a.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, key) {
				t.Fatalf("key reached the conversation: %q", b.Text)
			}
		}
	}
}

func TestWriteWithUnknownPlaceholderRefused(t *testing.T) {
	key := "ghp_" + strings.Repeat("aB3d", 9)
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"c.env","content":"TOKEN=[redacted]\n"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, &seesApprover{})
	a.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, tool.WriteFile{Root: root})
	p := filepath.Join(root, "c.env")
	orig := "TOKEN=" + key + "\n"
	os.WriteFile(p, []byte(orig), 0o644)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != orig {
		t.Fatalf("file changed: %q", got)
	}
	if r := lastSecretToolResult(a); !strings.Contains(r, "refused") || !strings.Contains(r, "[redacted]") {
		t.Fatalf("result = %q", r)
	}
}

func TestScrubOffLeavesPlaceholdersAlone(t *testing.T) {
	a := &Agent{Off: map[string]bool{"scrub": true}}
	in := []byte(`{"content":"[redacted]"}`)
	out, err := a.restoreSecrets("write_file", in)
	if err != nil || string(out) != string(in) {
		t.Fatalf("out=%s err=%v", out, err)
	}
}

// A file that already holds the literal "[redacted]" (this repo's own
// source) stays editable.
func TestEditFileContainingRedactionLiteral(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "edit_file", `{"path":"r.go","old_string":"x = \"[redacted]\"","new_string":"x = \"[redacted]\" // kept"}`),
		toolCall("t2", "write_file", `{"path":"r.go","content":"y = \"[redacted]\"\n"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, &seesApprover{})
	a.Root = root
	a.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, tool.WriteFile{Root: root}, tool.EditFile{Root: root})
	p := filepath.Join(root, "r.go")
	os.WriteFile(p, []byte("x = \"[redacted]\"\n"), 0o644)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "y = \"[redacted]\"\n" {
		t.Fatalf("file = %q; last result %q", got, lastSecretToolResult(a))
	}
}
