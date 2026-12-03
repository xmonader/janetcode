package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/diff"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/tool"
)

// offerProposal attaches the file the call would leave behind, so the
// prompt can offer to edit it first. Only edit_file and write_file are
// offered: each touches exactly one file whose whole new text is known
// before it runs, and each can take the user's version back as an input
// of its own (see tool.ContentWriter). The other edit tools change a
// notebook's cells, several files, or a syntax tree, and a whole-file
// text in an editor is not how the user would want to answer those.
func (a *Agent) offerProposal(ctx context.Context, t tool.Tool, u *llm.Block, call *ToolCall) {
	call.Proposal = nil
	if _, ok := a.Approver.(EditApprover); !ok || (u.Name != "edit_file" && u.Name != "write_file") {
		return
	}
	cw, ok := t.(tool.ContentWriter)
	if !ok {
		return
	}
	path, before, after, err := cw.Result(ctx, u.Input)
	if err != nil {
		return // the preview already says why the call cannot run
	}
	if _, err := cw.WithContent(u.Input, before, after); err != nil {
		return // an edit of an empty file: nothing for the edit to name
	}
	call.Proposal = &Proposal{Path: path, Before: before, After: after}
}

// takeUserVersion makes the user's edited text the call that runs: the
// same tool, the same path, its input restated by the tool itself. The
// gates that judge an input are put to the new one too, so an edit at the
// prompt is never a way past the accept locks, the test guard, the
// session mode or a deny rule. It returns why the call must not run, or
// "" once u and call carry the user's version. A refusal keeps the user's
// text (see keepUserVersion) and says where.
func (a *Agent) takeUserVersion(ctx context.Context, t tool.Tool, u *llm.Block, call *ToolCall, edited string) string {
	r := a.useUserVersion(ctx, t, u, call, edited)
	if r != "" && call.Proposal != nil {
		r += a.keepUserVersion(call.Proposal.Path, edited)
	}
	return r
}

// maxKeptVersions bounds how many saved user versions stay on disk.
const maxKeptVersions = 20

// keepUserVersion saves the user's text when it could not be written,
// and returns the sentence naming where ("" if it could not be saved
// either). The user may have spent minutes on it, and the file their
// editor saved to is gone by now; a refusal that also threw their work
// away would make e a gamble.
//
// The copy goes in the session's archive directory when there is one, so
// it lives with the rest of the session's state instead of piling up in
// the system temp directory, and only the newest maxKeptVersions stay.
func (a *Agent) keepUserVersion(path, text string) string {
	dir := ""
	if a.Archive != nil && a.Archive.Dir != "" {
		dir = filepath.Join(a.Archive.Dir, "yours")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			dir = ""
		}
	}
	f, err := os.CreateTemp(dir, "janetcode-yours-*"+filepath.Ext(path))
	if err != nil {
		return ""
	}
	_, werr := f.WriteString(text)
	if cerr := f.Close(); werr != nil || cerr != nil {
		os.Remove(f.Name())
		return ""
	}
	if dir != "" {
		pruneKept(dir, maxKeptVersions)
	}
	return " The user's version was kept at " + f.Name() + "."
}

// pruneKept removes the oldest saved versions in dir beyond keep.
func pruneKept(dir string, keep int) {
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) <= keep {
		return
	}
	type file struct {
		name string
		mod  time.Time
	}
	var files []file
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "janetcode-yours-") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, file{e.Name(), info.ModTime()})
		}
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files[keep:] {
		os.Remove(filepath.Join(dir, f.name))
	}
}

// useUserVersion is takeUserVersion without keeping a refused text.
func (a *Agent) useUserVersion(ctx context.Context, t tool.Tool, u *llm.Block, call *ToolCall, edited string) string {
	cw, ok := t.(tool.ContentWriter)
	if !ok || call.Proposal == nil {
		return "Not run: the user's edit could not be applied to this call."
	}
	p := call.Proposal
	label := a.proposalLabel(p.Path)
	// The user may have had the file open for minutes. If it moved on in
	// that time neither version is what anyone approved; writing the
	// user's over the change would lose it without a word.
	// Result resolves the path the way the write will, so a path the
	// workspace stopped admitting meanwhile is refused here in its words.
	_, now, _, err := cw.Result(ctx, u.Input)
	if err != nil {
		return "Not run: the user's edited version could not be applied: " + err.Error()
	}
	if now != p.Before {
		return fmt.Sprintf("Not run: %s changed while the user was editing your proposed change, so neither version was written. Read the file again before proposing the change.", label)
	}
	in, err := cw.WithContent(u.Input, p.Before, edited)
	if err != nil {
		return "Not run: the user's edited version could not be applied: " + err.Error()
	}
	if reason, denied := a.toolGate(t, in); denied {
		return reason
	}
	if reason := a.locks().Denial(t, in); reason != "" {
		return reason
	}
	if reason := a.locks().WritingDenial(t, in); reason != "" {
		return reason
	}
	next := *u
	next.Input = in
	if reason := a.testFileDenial(next); reason != "" {
		return reason
	}
	if _, verdict, rule, hard := a.ruleDecision(&next); hard != "" || verdict == perm.Denied {
		return fmt.Sprintf("Not run: the user's edited version is denied by permission rule %s.", rule)
	}
	u.Input, call.Input, call.UserEdited = in, in, true
	a.noteReplayed(u.ID, in)
	call.userText = edited
	// The prompt showed the user's diff; the transcript keeps showing it
	// once the call runs, not the model's.
	call.Preview = diff.Unified(label, p.Before, edited, 3)
	if call.Preview == "" {
		call.Preview = "(only the newline at the end of the file changes)"
	}
	return ""
}

// noteReplayed records the input that actually ran for call id.
func (a *Agent) noteReplayed(id string, in json.RawMessage) {
	a.msgMu.Lock()
	if a.replayed == nil {
		a.replayed = map[string]json.RawMessage{}
	}
	a.replayed[id] = in
	a.msgMu.Unlock()
}

// adoptReplayed makes the history say what ran. The assistant message
// holds the model's call, but for a change the user edited the file got
// the user's version, and everything that reads the history as evidence
// of what a call did (the claim check, the compaction record) would
// otherwise credit the file with text the user took out.
func (a *Agent) adoptReplayed() {
	a.msgMu.Lock()
	defer a.msgMu.Unlock()
	if len(a.replayed) == 0 {
		return
	}
	for i := len(a.Messages) - 1; i >= 0 && len(a.replayed) > 0; i-- {
		bs := a.Messages[i].Blocks
		for j := range bs {
			if in, ok := a.replayed[bs[j].ID]; ok && bs[j].Type == llm.BlockToolUse {
				bs[j].Input = in
				delete(a.replayed, bs[j].ID)
			}
		}
	}
	a.replayed = nil
}

// proposalLabel is a proposal's path as the prompt writes it: relative to
// the workspace when it is inside it.
func (a *Agent) proposalLabel(path string) string {
	if rel, err := filepath.Rel(a.displayRoot(), path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return path
}
