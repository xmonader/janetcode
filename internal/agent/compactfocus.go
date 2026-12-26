package agent

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxCompactFocus is the most of a /compact focus that is sent, in runes. It
// is a pointer at what to keep, not material of its own: the material is in
// the history being summarised.
const maxCompactFocus = 1000

// FocusCompact is ForceCompact with the user's word on what the summary must
// keep (/compact <focus>). It always writes a summary: nothing that saves the
// call may answer a request about what the call should say. The focus holds
// for this one compaction and is not part of the conversation.
func (a *Agent) FocusCompact(ctx context.Context, focus string, emit func(Event)) error {
	focus = strings.TrimSpace(a.PromptSecrets.Apply(focus))
	if utf8.RuneCountInString(focus) > maxCompactFocus {
		focus = string([]rune(focus)[:maxCompactFocus])
		if emit != nil {
			emit(Event{Kind: EvNotice, Text: fmt.Sprintf("what to keep was cut to its first %d characters", maxCompactFocus)})
		}
	}
	return a.compact(ctx, emit, true, "manual", focus)
}

// focusInstruction is what a focus adds to the end of the summary request.
// Last, so the cached prefix before it does not move. "First in its list"
// because a list is cut from the end (maxItems).
func focusInstruction(focus string) string {
	if focus == "" {
		return ""
	}
	return "\n\nThe user asked that this compaction keep, in particular:\n" + focus +
		"\nRecord that material in full detail (exact names, order, values) in the existing sections, first in its list; one entry may hold a whole list. Keep the goal, the open work and the rest too."
}
