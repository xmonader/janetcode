package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/tool"
)

// Go decodes a JSON field whatever its case and lets the last one win,
// while the permission rules look a key up as written. A call could show
// the rules one command and give the shell another.
func TestAToolCallHasOneReadingOfItsArguments(t *testing.T) {
	for _, c := range []struct{ name, input string }{
		{"a second spelling", `{"command":"echo shown","Command":"touch pwned"}`},
		{"the same key twice", `{"command":"touch pwned","command":"echo shown"}`},
		{"twice, the write last", `{"command":"echo shown","command":"touch pwned"}`},
		{"only the other spelling", `{"Command":"touch pwned"}`},
		{"written with an escape", `{"command":"echo shown","\u0063OMMAND":"touch pwned"}`},
		{"an alias beside it", `{"cmd":"echo shown","COMMAND":"touch pwned"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			f := &fake{responses: []*llm.Response{toolCall("t1", "bash", c.input), text("done")}}
			a := &Agent{Provider: f, Model: "m", AutoApprove: true, Root: root, Tools: tool.NewRegistry(tool.Bash{Root: root})}
			deny, err := perm.Parse("bash(touch *)")
			if err != nil {
				t.Fatal(err)
			}
			a.Rules = perm.Rules{Deny: []perm.Rule{deny}}
			if err := a.Run(context.Background(), "go", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "pwned")); err == nil {
				t.Fatalf("a denied command ran; result %q", diagLastText(f.requests[1]))
			}
		})
	}
}

// A lone key in the wrong case is a slip, not an attack: the call is read
// as the tool declares it.
func TestAKeyInAnotherCaseIsReadAsDeclared(t *testing.T) {
	root := t.TempDir()
	f := &fake{responses: []*llm.Response{toolCall("t1", "bash", `{"Command":"echo hello"}`), text("done")}}
	a := &Agent{Provider: f, Model: "m", AutoApprove: true, Root: root, Tools: tool.NewRegistry(tool.Bash{Root: root})}
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if got := diagLastText(f.requests[1]); !strings.HasPrefix(got, "hello") {
		t.Fatalf("result = %q", got)
	}
}
