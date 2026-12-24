package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/lsp"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/tool"
)

var renameBefore = map[string]string{"a.foo": "def old\n", "b.foo": "old()\n", "calc_test.foo": "x\n"}

// renameAgent has rename_symbol over the fake language server.
func renameAgent(t *testing.T, approver Approver, files map[string]string) (*Agent, *fake, string) {
	t.Helper()
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "rename_symbol", `{"path":"a.foo","symbol":"old","new_name":"fresh"}`),
		text("done"),
	}}
	a, root := newAgent(t, f, approver)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs("../lsp/testdata/fakels.py")
	if err != nil {
		t.Fatal(err)
	}
	m := lsp.New(root, lsp.Config{Timeout: 2, Servers: map[string]lsp.Server{
		"fake": {Command: []string{"python3", script, "--rename"}, Extensions: []string{".foo"}},
	}})
	t.Cleanup(m.Close)
	a.Tools.Add(tool.NewRenameSymbol(root, tool.NewLocal(root), &tool.Seen{}, &tool.IOCache{}, m))
	return a, f, root
}

func wantTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
}

// renameResult is what the model was told about its call.
func renameResult(f *fake) string {
	last := f.requests[len(f.requests)-1].Messages
	for _, b := range last[len(last)-1].Blocks {
		if b.Type == llm.BlockToolResult {
			return b.Text
		}
	}
	return ""
}

func TestRenameSymbolAsksAboutEveryFileAndUndoes(t *testing.T) {
	var asked []ToolCall
	a, f, root := renameAgent(t, ApproverFunc(func(_ context.Context, c ToolCall) (Decision, error) {
		asked = append(asked, c)
		return Allow, nil
	}), renameBefore)
	var diagnosed []string
	a.Off = map[string]bool{"asyncdiag": true}
	a.Diagnose = func(_ context.Context, p string) string { diagnosed = append(diagnosed, p); return "" }
	if err := a.Run(context.Background(), "rename old", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || !strings.Contains(asked[0].Preview, "a.foo") || !strings.Contains(asked[0].Preview, "+fresh()") {
		t.Fatalf("asked = %+v", asked)
	}
	wantTree(t, root, map[string]string{"a.foo": "def fresh\n", "b.foo": "fresh()\n"})
	if got := renameResult(f); !strings.HasPrefix(got, "Renamed old to fresh: 2 edits in 2 files") {
		t.Errorf("result = %q", got)
	}
	if strings.Join(diagnosed, " ") != "a.foo b.foo" {
		t.Errorf("diagnosed = %q", diagnosed)
	}
	if _, err := a.Undo(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantTree(t, root, renameBefore)
}

func TestRenameSymbolGates(t *testing.T) {
	yes := ApproverFunc(func(context.Context, ToolCall) (Decision, error) { return Allow, nil })
	withTest := map[string]string{"a.foo": "def old\n", "calc_test.foo": "old()\n"}
	for name, c := range map[string]struct {
		files map[string]string
		setup func(a *Agent)
		want  string
	}{
		// The denied file is not the one the call names.
		"a deny rule on the second file": {renameBefore, func(a *Agent) {
			r, err := perm.Parse("rename_symbol(b.foo)")
			if err != nil {
				panic(err)
			}
			a.AddRule(perm.Denied, r)
		}, "Denied by permission rule"},
		"read-only mode": {renameBefore, func(a *Agent) { a.ReadOnly = true }, "read-only"},
		"the test guard": {withTest, func(a *Agent) { a.TestGuard = true }, "is a test file"},
		"a denied approval": {renameBefore, func(a *Agent) {
			a.Approver = ApproverFunc(func(context.Context, ToolCall) (Decision, error) { return Deny, nil })
		}, "denied"},
	} {
		a, f, root := renameAgent(t, yes, c.files)
		c.setup(a)
		if err := a.Run(context.Background(), "rename old", func(Event) {}); err != nil {
			t.Fatal(err)
		}
		if got := renameResult(f); !strings.Contains(got, c.want) {
			t.Errorf("%s: result = %q, want %q", name, got, c.want)
		}
		wantTree(t, root, c.files)
	}
}

// A protected path among the files asks even with edits auto-approved.
func TestRenameSymbolProtectedPathAsks(t *testing.T) {
	var warnings []string
	a, _, root := renameAgent(t, ApproverFunc(func(_ context.Context, c ToolCall) (Decision, error) {
		warnings = append(warnings, c.Warning)
		return Deny, nil
	}), renameBefore)
	a.AutoEdits = true
	a.Protected = perm.NewProtected([]string{"**/b.foo"})
	if err := a.Run(context.Background(), "rename old", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "b.foo") {
		t.Fatalf("warnings = %q", warnings)
	}
	wantTree(t, root, renameBefore)
}
