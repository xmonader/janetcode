package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/xmonader/janetcode/internal/llm"
)

// context_edit (config context_edit) is the second FreeHand idea: the
// model decides what stays in its own context. FreeHand hands the model
// its transcript as a file to rewrite; here the model names past tool
// calls and says what to keep of each, so a call and its result can
// never come apart and the history keeps its shape. The edits are
// queued while the step's tools run and applied by the turn before its
// next request, and logged as in-place replacements so a resumed
// session folds to the edited history. Only the parent session has the
// tool (parentOnlyTool): a subagent's Parent would be the session's
// agent, whose history the subagent must not touch.

// ContextEdit is the tool. Parent is the agent whose history it edits.
type ContextEdit struct{ Parent *Agent }

// elideAt is the length past which a string argument of an edited call
// is replaced: long enough to keep paths, commands and patterns, short
// enough to drop a written file's content.
const elideAt = 300

const elided = "[elided by context_edit]"

func (*ContextEdit) Name() string   { return "context_edit" }
func (*ContextEdit) Mutating() bool { return false }
func (*ContextEdit) Description() string {
	return "Shrink your own context. For each earlier tool call you name by its id, its result is replaced by the text you keep " +
		"(a short note of what still matters, or nothing), and any argument longer than " + fmt.Sprint(elideAt) + " characters " +
		"(a written file's content, a long patch) is elided. Use it to drop output you have finished with: a file you read and " +
		"have already acted on, a long test log once it passes, a search whose hits you used. The edit applies from your next " +
		"request. Each edit makes the provider re-read everything after the earliest edited call without its cache, so edit " +
		"in batches, and edit results that are large and done, not every step. Results of calls in the same step as this one " +
		"cannot be edited yet."
}
func (*ContextEdit) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{
"edits":{"type":"array","minItems":1,"items":{"type":"object","properties":{
"id":{"type":"string","description":"The id of an earlier tool call"},
"keep":{"type":"string","description":"What to keep of its result, shorter than the result; empty drops it"}},
"required":["id","keep"],"additionalProperties":false}}},
"required":["edits"],"additionalProperties":false}`)
}

// ctxEdit is one queued replacement, keyed by the harness's own id for
// the call, which is unique where the provider's may not be. An edit
// queued against a history since replaced (/clear, /resume) matches
// nothing and is dropped.
type ctxEdit struct{ id, keep string }

// ctxEdits is the queue between the tool, which runs beside the step's
// other tools, and the turn, which owns the history.
type ctxEdits struct {
	mu      sync.Mutex
	pending []ctxEdit
}

func (t *ContextEdit) Run(_ context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Edits []struct {
			ID   string `json:"id"`
			Keep string `json:"keep"`
		} `json:"edits"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return "", fmt.Errorf("context_edit: %w", err)
	}
	if len(in.Edits) == 0 {
		return "", errors.New("context_edit: no edits given")
	}
	results := editableCalls(t.Parent.MessagesSnapshot())
	var bad []string
	queue := make([]ctxEdit, 0, len(in.Edits))
	saved := 0
	seen := map[string]bool{}
	for _, e := range in.Edits {
		id := strings.TrimSpace(e.ID)
		calls := results[id]
		switch {
		case len(calls) == 0:
			bad = append(bad, fmt.Sprintf("%q: no earlier tool call has this id", id))
			continue
		case len(calls) > 1:
			// A provider that numbers calls per reply (call_0) reuses ids;
			// editing all of them would remove what the model meant to keep.
			bad = append(bad, fmt.Sprintf("%q: %d earlier calls share this id, so it cannot say which one", id, len(calls)))
			continue
		case seen[id]:
			bad = append(bad, fmt.Sprintf("%q: named twice", id))
			continue
		}
		old := calls[0].text
		keep := ctxKept(e.Keep)
		if len(keep) >= len(old) {
			bad = append(bad, fmt.Sprintf("%q: what you keep is not shorter than the result (%d characters)", id, len(old)))
			continue
		}
		seen[id] = true
		saved += estimateTokens(old) - estimateTokens(keep)
		queue = append(queue, ctxEdit{id: calls[0].harnessID, keep: keep})
	}
	if len(bad) > 0 {
		// All or nothing: a partly applied batch leaves the model unsure
		// what its context now holds.
		return "", errors.New("context_edit: nothing changed: " + strings.Join(bad, "; "))
	}
	t.Parent.edits.mu.Lock()
	t.Parent.edits.pending = append(t.Parent.edits.pending, queue...)
	t.Parent.edits.mu.Unlock()
	return fmt.Sprintf("%d result(s) will be replaced before your next request, about %d tokens fewer (arguments over %d characters are elided too)",
		len(queue), saved, elideAt), nil
}

// ctxKept is the text a kept result reads as.
func ctxKept(keep string) string {
	keep = strings.TrimSpace(keep)
	if keep == "" {
		return "[result removed by context_edit]"
	}
	return "[result shortened by context_edit] " + keep
}

// editableCall is one answered call as the model saw it.
type editableCall struct{ harnessID, text string }

// editableCalls maps each tool call id the model has seen (the provider's
// own, where the harness renamed one) to the answered calls with that id.
func editableCalls(msgs []llm.Message) map[string][]editableCall {
	seenAs := map[string]string{} // harness id -> the id the model saw
	out := map[string][]editableCall{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Type {
			case llm.BlockToolUse:
				seenAs[b.ID] = replyID(b)
			case llm.BlockToolResult:
				if id, ok := seenAs[b.ToolUseID]; ok {
					out[id] = append(out[id], editableCall{harnessID: b.ToolUseID, text: b.Text})
				}
			}
		}
	}
	return out
}

// applyContextEdits makes the queued edits and records them on the log.
// It runs on the turn's goroutine, the history's only writer, and writes
// through the locked setters other goroutines' snapshots respect. It
// reports how many results changed.
func (a *Agent) applyContextEdits() int {
	a.edits.mu.Lock()
	queue := a.edits.pending
	a.edits.pending = nil
	a.edits.mu.Unlock()
	if len(queue) == 0 {
		return 0
	}
	keep := make(map[string]string, len(queue))
	for _, e := range queue {
		keep[e.id] = e.keep // a later edit of the same call wins
	}
	n := 0
	for i := range a.Messages {
		for j, b := range a.Messages[i].Blocks {
			switch b.Type {
			case llm.BlockToolUse:
				if _, ok := keep[b.ID]; ok {
					if in := elideInput(b.Input); !bytes.Equal(in, b.Input) {
						a.setBlockInput(i, j, in)
					}
				}
			case llm.BlockToolResult:
				if k, ok := keep[b.ToolUseID]; ok && b.Text != k {
					a.setBlockText(i, j, k)
					n++
				}
			}
		}
	}
	if n > 0 {
		// The provider's last count no longer describes the history: the
		// estimate starts again from the text, and the cache miss the
		// edit causes is not booked as waste.
		a.contextManager.rewritten()
		a.syncSurface()
	}
	return n
}

// elideInput replaces the long string values of a call's arguments,
// keeping the object valid JSON. Arguments that are not a JSON object
// are left as they are.
func elideInput(in json.RawMessage) json.RawMessage {
	var args map[string]any
	if json.Unmarshal(in, &args) != nil || args == nil {
		return in
	}
	changed := false
	for k, v := range args {
		if s, ok := v.(string); ok && len(s) > elideAt {
			args[k] = elided
			changed = true
		}
	}
	if !changed {
		return in
	}
	out, err := json.Marshal(args)
	if err != nil {
		return in
	}
	return out
}

// SetContextEdit offers or withdraws the context_edit tool from the next
// turn on (/config context_edit). Edits already queued still apply.
func (a *Agent) SetContextEdit(on bool) {
	if on {
		a.Tools.Add(&ContextEdit{Parent: a})
	} else {
		a.Tools.Remove("context_edit")
	}
}

// ContextEditOn reports whether the model is offered context_edit.
func (a *Agent) ContextEditOn() bool {
	_, ok := a.Tools.Get("context_edit")
	return ok
}
