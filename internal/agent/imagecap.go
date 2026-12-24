package agent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// The image cap. An image stays in the history, so every later request
// re-sends it, and providers refuse a request with too many. Only the
// newest ones are sent; an older one is a line of text in the request,
// while the history and the session log keep it. The choice depends on the
// history alone, so a resumed session builds the same request.

// maxRequestImages is the most images one request carries: the smallest of
// the large providers' limits (Claude models with a 200k window take 100,
// other Claude models 600, OpenAI 1500, Gemini 3000), so ordinary sessions
// never reach it. A server with a lower limit says so when it refuses, and
// the session then keeps to that (see learnImageLimit).
const maxRequestImages = 100

// imageLimit is a lower limit a server stated for a model.
type imageLimit struct {
	model string
	n     int
}

func (a *Agent) imageLimitFor(model string) int {
	a.featMu.RLock()
	defer a.featMu.RUnlock()
	if l := a.learnedImages; l.n > 0 && l.model == model {
		return l.n
	}
	return maxRequestImages
}

// imagesToOmit is how many of the oldest images a request for model leaves
// out. They go in batches of half the limit, so the start of the request,
// and the cached prefix with it, changes once in many images and not on
// every one.
func (a *Agent) imagesToOmit(msgs []llm.Message, model string) int {
	if a.Off["imagecap"] {
		return 0
	}
	limit := a.imageLimitFor(model)
	over := countImages(msgs) - limit
	if over <= 0 {
		return 0
	}
	batch := max(limit/2, 1)
	return (over + batch - 1) / batch * batch
}

func countImages(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockImage {
				n++
			}
		}
	}
	return n
}

// promptIndex is the message the user sent last, or -1: the images in it
// are never left out. Tool results and the harness's own messages are not
// it.
func promptIndex(msgs []llm.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != llm.RoleUser || hasToolResult(msgs[i]) {
			continue
		}
		for _, b := range msgs[i].Blocks {
			if !b.Synthetic {
				return i
			}
		}
	}
	return -1
}

// omitImages returns msgs with the omit oldest images, those of the message
// at keep apart, replaced by a note. Unchanged messages are shared; with
// nothing to omit msgs itself is returned.
func omitImages(msgs []llm.Message, omit, keep, limit int) []llm.Message {
	if omit <= 0 {
		return msgs
	}
	note := llm.Block{Type: llm.BlockText, Synthetic: true,
		Text: fmt.Sprintf("[earlier image not sent: a request carries only the newest images, at most %d]", limit)}
	var out []llm.Message
	for i, m := range msgs {
		if omit == 0 {
			break
		}
		if i == keep || !blocksHaveImage(m.Blocks) {
			continue
		}
		blocks := append([]llm.Block(nil), m.Blocks...)
		for j := range blocks {
			if omit > 0 && blocks[j].Type == llm.BlockImage {
				blocks[j] = note
				omit--
			}
		}
		if out == nil {
			out = append([]llm.Message(nil), msgs...)
		}
		out[i].Blocks = blocks
	}
	if out == nil {
		return msgs
	}
	return out
}

// capImages is msgs as a request to model should carry it.
func (a *Agent) capImages(msgs []llm.Message, model string) []llm.Message {
	omit := a.imagesToOmit(msgs, model)
	if omit == 0 {
		return msgs
	}
	return omitImages(msgs, omit, promptIndex(msgs), a.imageLimitFor(model))
}

// noteOmittedImages says when more images start being left out, and marks
// the change of prefix as expected rather than a cache fault.
func (a *Agent) noteOmittedImages(model string, emit func(Event)) {
	omit := a.imagesToOmit(a.Messages, model)
	if omit == a.imagesOmitted {
		return
	}
	a.historyRewritten = true
	if omit > a.imagesOmitted {
		emit(Event{Kind: EvNotice, Text: fmt.Sprintf("requests now leave out the %d oldest images (at most %d are sent); the session keeps them", omit, a.imageLimitFor(model))})
	}
	a.imagesOmitted = omit
}

// statedImageLimit matches the count in a refusal such as "At most 1
// image(s) may be provided in one request".
var statedImageLimit = regexp.MustCompile(`(?:at most|maximum(?: number)?(?: of)?|limit of|no more than)\s+(\d+)\s+images?\b`)

// learnImageLimit takes the limit a provider's refusal states, when keeping
// to it would cure the request without touching the user's own message. It
// reports whether the request is worth sending again.
func (a *Agent) learnImageLimit(err error) bool {
	m := statedImageLimit.FindStringSubmatch(strings.ToLower(err.Error()))
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1])
	model := a.lastSentModel
	if n <= 0 || n >= a.imageLimitFor(model) || countImages(a.Messages) <= n {
		return false
	}
	if i := promptIndex(a.Messages); i >= 0 && countImages(a.Messages[i:i+1]) > n {
		return false
	}
	a.featMu.Lock()
	a.learnedImages = imageLimit{model, n}
	a.featMu.Unlock()
	return true
}
