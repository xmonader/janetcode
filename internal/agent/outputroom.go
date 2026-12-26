package agent

import (
	"errors"
	"fmt"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// A provider refuses a request whose input plus max_tokens is over the
// window even when the input alone fits with plenty to spare. Compacting
// for that threw history away, and paid for a summary, to make room a
// smaller max_tokens makes for nothing.

// outputRoom is what such a refusal taught about one model.
type outputRoom struct {
	model  string
	window int
	// input is the refused request's own count, exact for as long as the
	// history still has msgs messages; after that the estimate is used.
	input, msgs int
	// asked is the output limit that was refused, standing in for an
	// unset one, which the provider fills in itself.
	asked int
}

// outputFloor is the least room worth a resend rather than a compaction.
// Below about 4k tokens a reply that writes a file is cut off and thrown
// away; a small window cannot spare that much, so it is an eighth of the
// window there, and never under 1k.
func outputFloor(window int) int { return max(1024, min(4096, window/8)) }

// outputMargin is left unused beside the reply: servers count a few tokens
// of framing differently from one request to the next.
func outputMargin(window int) int { return max(64, window/200) }

// fitOutput reads err as a refusal for lack of output room and, when a
// useful reply still fits, remembers the limit and reports that the request
// is worth sending again.
func (a *Agent) fitOutput(err error, model string, emit func(Event)) bool {
	o, ok := llm.ParseOutputOverflow(llm.ClassifyText(err))
	if !ok {
		return false
	}
	room := o.Window - o.Input - outputMargin(o.Window)
	if room < outputFloor(o.Window) || room >= o.Output {
		return false
	}
	a.outRoom = outputRoom{model: model, window: o.Window, input: o.Input, msgs: len(a.Messages), asked: o.Output}
	emit(Event{Kind: EvNotice, Text: fmt.Sprintf("the input and max_tokens were over the model's %s window; asking again with room for a reply of %s", textfmt.Tokens(o.Window), textfmt.Tokens(room))})
	return true
}

// roomFor is the output limit to send model, want cut to what the window
// is known to have left, so that a refused request is not sent again on
// every later call. It never goes under the floor: a history that leaves
// less is refused, and compacted.
func (a *Agent) roomFor(model string, want int) int {
	r := a.outRoom
	if r.window == 0 || r.model != model {
		return want
	}
	input := r.input
	if len(a.Messages) != r.msgs {
		input = a.EstimateTokens()
	}
	room := max(r.window-input-outputMargin(r.window), outputFloor(r.window))
	asked := want
	if asked <= 0 {
		asked = r.asked
	}
	if room >= asked {
		return want
	}
	return room
}

// isBadRequest reports a refusal of the request itself.
func isBadRequest(err error) bool {
	var se llm.StatusError
	return errors.As(err, &se) && (se.HTTPStatus() == 400 || se.HTTPStatus() == 422)
}
