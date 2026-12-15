package agent

import "github.com/xmonader/janetcode/internal/llm"

// A prompt cancelled before the model answered stays at the end of the
// history, and the next prompt is merged into the same user message. Read
// together they were one request: a mistyped "create /yolo", cancelled at
// once, sent the next turn off to run mkdir -p /yolo.

// droppedPromptNote stands between a cancelled prompt and the next one.
const droppedPromptNote = "[harness] The user cancelled the message above before it was answered. Do not act on it unless what they say next refers back to it (\"continue\", \"also ...\")."

// unansweredPrompt is the history's length when it ends in a prompt no
// reply followed, else 0.
func (a *Agent) unansweredPrompt() int {
	n := len(a.Messages)
	if n == 0 || a.Messages[n-1].Role != llm.RoleUser || hasToolResult(a.Messages[n-1]) {
		return 0
	}
	for _, b := range a.Messages[n-1].Blocks {
		if !b.Synthetic {
			return n
		}
	}
	return 0 // the harness's own words, not a prompt
}
