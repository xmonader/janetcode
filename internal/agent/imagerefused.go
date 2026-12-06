package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// maxImageRefusals bounds the replace-and-retry per turn.
const maxImageRefusals = 1

// imageRefusal reports whether err is the provider refusing the request
// itself (400/413/415/422) over something it names as image content, and
// not a limit, a tool call, or the reasoning the provider wants replayed:
// the cases that have their own handling. An unrelated 400 (a bad model
// name, say) must not cost the user an attachment.
func imageRefusal(err error) bool {
	var se llm.StatusError
	if err == nil || !errors.As(err, &se) {
		return false
	}
	switch se.HTTPStatus() {
	case 400, 413, 415, 422:
	default:
		return false
	}
	if llm.Retryable(err) || llm.IsToolCallRejected(err) || isContextOverflow(err) ||
		llm.PermanentLimit(llm.ClassifyText(err)) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "reasoning") {
		return false
	}
	for _, w := range imageWords {
		if strings.Contains(msg, w) {
			return true
		}
	}
	return false
}

// imageWords are what providers say when they refuse image input.
var imageWords = []string{"image", "media", "mime", "base64", "vision", "picture", "multimodal", "multi-modal"}

// dropRefusedImages swaps the images in the user messages since the last
// assistant reply for a text note, so a request the provider refused over
// an unreadable image is not resent as it was every later turn. It reports
// whether there was an image to drop.
func (a *Agent) dropRefusedImages(err error) bool {
	reason := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(reason); len(r) > 200 {
		reason = string(r[:200]) + "..."
	}
	note := fmt.Sprintf("[image removed: the model provider rejected the request that carried it (%s)]", reason)
	a.msgMu.Lock()
	dropped := false
	for i := len(a.Messages) - 1; i >= 0 && a.Messages[i].Role == llm.RoleUser; i-- {
		blocks := append([]llm.Block(nil), a.Messages[i].Blocks...)
		for j, b := range blocks {
			if b.Type == llm.BlockImage {
				blocks[j] = llm.Block{Type: llm.BlockText, Text: note, Synthetic: true}
				dropped = true
			}
		}
		a.Messages[i].Blocks = blocks
	}
	a.msgMu.Unlock()
	if dropped {
		a.syncSurface()
	}
	return dropped
}
