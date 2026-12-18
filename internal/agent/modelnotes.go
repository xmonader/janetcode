package agent

import (
	"path"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// MatchModel reports whether a model id matches any of the path.Match globs
// (case-insensitive, provider prefix ignored). An empty list matches nothing.
func MatchModel(id string, globs []string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	for _, p := range globs {
		if ok, _ := path.Match(strings.ToLower(p), id); ok {
			return true
		}
	}
	return false
}

// turnNoteText is appended to the user message for models in turn_note_models.
// It sits in the user turn, not the system prompt, where some models weigh it
// more heavily.
const turnNoteText = "Note: a reply with no tool call ends this turn. While work remains, do not send a progress or status line as your reply: make the next tool call instead. Reply in plain text only when the task is done or you need an answer from the user."

// batchNoteText is the one static system-prompt line for models in
// batch_note_models.
const batchNoteText = "\n\nSend every tool call you already know you need in a single response, not one per step; only wait for a result when a later call depends on it."

// withTurnNote adds the turn-ending note to a new user turn as a synthetic
// block, for the models turn_note_models names. Earlier messages are never
// touched.
func (a *Agent) withTurnNote(blocks []llm.Block) []llm.Block {
	if !MatchModel(a.Settings().Model, a.TurnNoteModels) {
		return blocks
	}
	return append(blocks[:len(blocks):len(blocks)], llm.Block{Type: llm.BlockText, Text: turnNoteText, Synthetic: true})
}

// batchNote is the system-prompt line for the current model, or "".
func (a *Agent) batchNote() string {
	if MatchModel(a.Settings().Model, a.BatchNoteModels) {
		return batchNoteText
	}
	return ""
}
