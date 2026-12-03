package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// editApprover answers every prompt with answer(call), recording what it
// was shown.
type editApprover struct {
	answer func(ToolCall) Approval
	calls  []ToolCall
}

func (e *editApprover) Approve(ctx context.Context, c ToolCall) (Decision, error) {
	a, err := e.ApproveWithEdit(ctx, c)
	return a.Decision, err
}

func (e *editApprover) ApproveWithReason(ctx context.Context, c ToolCall) (Decision, string, error) {
	a, err := e.ApproveWithEdit(ctx, c)
	return a.Decision, a.Reason, err
}

func (e *editApprover) ApproveWithRule(ctx context.Context, c ToolCall) (Decision, string, string, error) {
	a, err := e.ApproveWithEdit(ctx, c)
	return a.Decision, a.Reason, a.Rule, err
}

func (e *editApprover) ApproveWithEdit(_ context.Context, c ToolCall) (Approval, error) {
	e.calls = append(e.calls, c)
	return e.answer(c), nil
}

func editedTo(s string) func(ToolCall) Approval {
	return func(ToolCall) Approval { return Approval{Decision: Allow, Edited: &s} }
}

// proposalAgent is an agent with edit_file and write_file over root, in
// ask mode, answered by ap.
func proposalAgent(t *testing.T, f *fake, ap Approver) (*Agent, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		Provider: f, Model: "m", System: "sys", Root: root,
		Tools: tool.NewRegistry(tool.ReadFile{Root: root}, tool.WriteFile{Root: root}, tool.EditFile{Root: root}),
	}
	a.Approver = ap
	return a, root
}

// TestUserEditedVersionIsWritten: the prompt is shown the file the call
// would leave behind; the user's version of it is what lands, for an edit
// and for a write, and the model is told so it does not put its own back.
func TestUserEditedVersionIsWritten(t *testing.T) {
	for name, call := range map[string]*llm.Response{
		"edit_file":  toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"BETA"}`),
		"write_file": toolCall("c1", "write_file", `{"path":"new.txt","content":"alpha\nBETA\n"}`),
	} {
		t.Run(name, func(t *testing.T) {
			ap := &editApprover{answer: editedTo("alpha\nmine\n")}
			a, root := proposalAgent(t, &fake{responses: []*llm.Response{call, text("ok")}}, ap)
			evs, emit := collect()
			if err := a.Run(context.Background(), "change it", emit); err != nil {
				t.Fatal(err)
			}
			if len(ap.calls) != 1 || ap.calls[0].Proposal == nil || ap.calls[0].Proposal.After != "alpha\nBETA\n" {
				t.Fatalf("the prompt was not offered the proposed file: %+v", ap.calls)
			}
			path := ap.calls[0].Proposal.Path
			if filepath.Dir(path) != root {
				t.Fatalf("proposal path = %q", path)
			}
			if data, _ := os.ReadFile(path); string(data) != "alpha\nmine\n" {
				t.Fatalf("file = %q, want the user's version", data)
			}
			res := toolResults(a)
			if len(res) != 1 || !strings.HasPrefix(res[0], UserEditedNote) {
				t.Fatalf("tool result does not say the user edited it: %q", res)
			}
			for _, e := range *evs {
				if e.Kind == EvToolRun && (!e.Call.UserEdited || !strings.Contains(e.Call.Preview, "+mine")) {
					t.Fatalf("the run event shows the model's change: %+v", e.Call)
				}
			}
		})
	}
}

// TestUserEditIgnoredOnDenialAndUnofferedCalls: content handed back with
// a denial, or for a call that was offered no proposal, writes nothing.
func TestUserEditIgnoredOnDenialAndUnofferedCalls(t *testing.T) {
	mine := "mine\n"
	ap := &editApprover{answer: func(ToolCall) Approval { return Approval{Decision: Deny, Edited: &mine} }}
	a, root := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"BETA"}`), text("ok"),
	}}, ap)
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "alpha\nbeta\n" {
		t.Fatalf("a denial wrote %q", data)
	}

	// An edit of an empty file cannot be restated, so it is not offered,
	// and content handed back anyway is not written.
	ap = &editApprover{answer: editedTo(mine)}
	a, root = proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"e.txt","from_line":1,"to_line":1,"new_string":"model"}`), text("ok"),
	}}, ap)
	os.WriteFile(filepath.Join(root, "e.txt"), nil, 0o644)
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range ap.calls {
		if c.Proposal != nil {
			t.Fatalf("an empty file was offered for editing: %+v", c.Proposal)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, "e.txt")); string(data) == mine {
		t.Fatal("content was written for a call that offered no proposal")
	}
}

// TestUserEditRefusedWhenTheFileMoved: a file that changed while the user
// was editing gets neither version, and the model is told why.
func TestUserEditRefusedWhenTheFileMoved(t *testing.T) {
	var root string
	ap := &editApprover{answer: func(ToolCall) Approval {
		// Something else appends to the file while the editor is open.
		os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha\nbeta\ngamma\n"), 0o644)
		s := "mine\n"
		return Approval{Decision: Allow, Edited: &s}
	}}
	a, r := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"BETA"}`), text("ok"),
	}}, ap)
	root = r
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "alpha\nbeta\ngamma\n" {
		t.Fatalf("file = %q, want the change made meanwhile kept", data)
	}
	res := toolResults(a)
	if len(res) != 1 || !strings.Contains(res[0], "changed while the user was editing") {
		t.Fatalf("result = %q", res)
	}
	// The user's work is not thrown away with the refusal.
	_, kept, ok := strings.Cut(res[0], "The user's version was kept at ")
	if !ok {
		t.Fatalf("the refusal does not say where the user's version is: %q", res[0])
	}
	kept = strings.TrimSuffix(strings.Fields(kept)[0], ".")
	defer os.Remove(kept)
	if data, err := os.ReadFile(kept); err != nil || string(data) != "mine\n" {
		t.Fatalf("kept file = %q, %v", data, err)
	}
}

// TestUserEditRecordedForUndo: the provenance record holds the user's
// version, and undo puts the file back as it was before the call.
func TestUserEditRecordedForUndo(t *testing.T) {
	ap := &editApprover{answer: editedTo("alpha\nmine\n")}
	a, root := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"BETA"}`), text("ok"),
	}}, ap)
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if n := len(a.cp.changes); n != 1 || string(a.cp.changes[0].After) != "alpha\nmine\n" {
		t.Fatalf("changes = %+v, want one holding the user's version", a.cp.changes)
	}
	if _, err := a.Undo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "alpha\nbeta\n" {
		t.Fatalf("after undo file = %q", data)
	}
}

// TestUserEditStillAdmitted: the workspace's admission rules judge the
// user's version too. The file is admitted when the prompt comes up and
// dropped while the editor is open; the edited write is refused, as the
// model's would be.
func TestUserEditStillAdmitted(t *testing.T) {
	var ws *tool.Workspace
	var root string
	ap := &editApprover{answer: func(ToolCall) Approval {
		ws.Admission().Remove(root, filepath.Join(root, "other.txt"))
		s := "mine\n"
		return Approval{Decision: Allow, Edited: &s}
	}}
	f := &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"other.txt","old_string":"x","new_string":"y"}`), text("ok"),
	}}
	a, w, r := admitAgent(t, f, map[string]string{"other.txt": "x\n"}, "other.txt")
	ws, root = w, r
	a.AutoApprove = false
	a.Approver = ap
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if len(ap.calls) != 1 || ap.calls[0].Proposal == nil {
		t.Fatalf("the call was not put to the user with a proposal: %+v", ap.calls)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "other.txt")); string(data) != "x\n" {
		t.Fatalf("a file no longer admitted was written: %q", data)
	}
	if res := toolResults(a); len(res) != 1 || !strings.Contains(strings.ToLower(res[0]), "admit") {
		t.Fatalf("result = %q", res)
	}
}

// TestEditedEditFileLogsTheContentOnce: the call that ran is logged with
// the user's file once and a hash of what it replaced, not the earlier
// file and the new one together, and the history (what the claim check
// reads) shows the user's text rather than the model's.
func TestEditedEditFileLogsTheContentOnce(t *testing.T) {
	ap := &editApprover{answer: editedTo("alpha\nUSER-MARKER\n")}
	a, _ := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"MODEL-MARKER"}`), text("ok"),
	}}, ap)
	log := &session.Memory{}
	a.Log = log
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	var args string
	for _, e := range log.Events() {
		if e.Type == session.TypeToolCall {
			args = e.Arguments
		}
	}
	if strings.Count(args, "USER-MARKER") != 1 || strings.Contains(args, "old_string") || !strings.Contains(args, `"expected_sha256"`) {
		t.Fatalf("logged call = %s", args)
	}
	var proof string
	for _, w := range gatherProofs(a.Messages, "") {
		proof += w.out
	}
	if !strings.Contains(proof, "USER-MARKER") || strings.Contains(proof, "MODEL-MARKER") {
		t.Fatalf("the claim check's evidence is the model's call, not the user's: %q", proof)
	}
}

// racyEdit changes the file after the user's version was accepted and
// before it is written, the window the hash exists for.
type racyEdit struct {
	tool.EditFile
	path string
}

func (r racyEdit) Run(ctx context.Context, in json.RawMessage) (string, error) {
	os.WriteFile(r.path, []byte("alpha\nbeta \n"), 0o644) // whitespace only
	return r.EditFile.Run(ctx, in)
}

// TestUserEditRefusedWhenTheFileMovesBeforeTheWrite: a change that lands
// after the prompt's own check is caught by the write itself, nothing is
// written, and the user's version is kept.
func TestUserEditRefusedWhenTheFileMovesBeforeTheWrite(t *testing.T) {
	ap := &editApprover{answer: editedTo("mine\n")}
	a, root := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "edit_file", `{"path":"a.txt","old_string":"beta","new_string":"BETA"}`), text("ok"),
	}}, ap)
	a.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, racyEdit{tool.EditFile{Root: root}, filepath.Join(root, "a.txt")})
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "alpha\nbeta \n" {
		t.Fatalf("file = %q, want the other change kept", data)
	}
	res := toolResults(a)
	if len(res) != 1 || !strings.Contains(res[0], "changed while you were editing it; nothing was written") || !strings.Contains(res[0], "The user's version was kept at ") {
		t.Fatalf("result = %q", res)
	}
	_, kept, _ := strings.Cut(res[0], "The user's version was kept at ")
	kept = strings.TrimSuffix(strings.Fields(kept)[0], ".]")
	defer os.Remove(kept)
	if data, err := os.ReadFile(kept); err != nil || string(data) != "mine\n" {
		t.Fatalf("kept file = %q, %v", data, err)
	}
}

// TestModelCannotSendThePrecondition: expected_sha256 is the agent's own.
// A model that sends one has it dropped, so the write is judged as the
// model wrote it, not against a hash it picked.
func TestModelCannotSendThePrecondition(t *testing.T) {
	ap := &editApprover{answer: func(ToolCall) Approval { return Approval{Decision: Allow} }}
	a, root := proposalAgent(t, &fake{responses: []*llm.Response{
		toolCall("c1", "write_file", `{"path":"a.txt","content":"model\n","expected_sha256":"00"}`), text("ok"),
	}}, ap)
	if err := a.Run(context.Background(), "x", nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "model\n" {
		t.Fatalf("file = %q, want the model's write to go through with its hash ignored", data)
	}
}
