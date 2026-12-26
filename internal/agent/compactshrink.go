package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// The summary request replays the history it is about, so it is the one
// request that cannot be shortened by compacting. A session moved to a
// model with a smaller window, or one that grew past it in a single step,
// was left unable to compact at all. When that request does not fit, it is
// made again from a transcript cut to a size the window holds.

// shortResult is what one tool call or result keeps in the shortened
// transcript, on the first attempt and on the second.
var shortResult = []int{pruneKeep, pruneKeep / 4}

// summariseShort asks for the summary from a shortened transcript of head,
// with no tool schemas. cause is the overflow that sent it here; it is
// returned when nothing smaller fits either. The transcript is a copy: the
// history, and so the archive of it, stays whole.
func (a *Agent) summariseShort(ctx context.Context, head []llm.Message, instruction string, schema *llm.Schema, cause error) (*llm.Response, error) {
	s := a.Settings()
	window := s.EffectiveWindow()
	stated := windowFromError(cause)
	if o, ok := llm.ParseOutputOverflow(llm.ClassifyText(cause)); ok {
		stated = o.Window
	}
	if stated > 0 && (window <= 0 || stated < window) {
		window = stated
	}
	if window <= 0 {
		// Nothing says how much fits: half of what was refused.
		for _, m := range head {
			window += messageTokens(m)
		}
		window /= 2
	}
	// Room for the note, then the instruction and a tenth for the error in
	// estimating tokens from bytes.
	out := max(1024, min(8192, window/8))
	if s.MaxTokens > 0 {
		out = min(out, s.MaxTokens)
	}
	budget := max(1000, window-out-estimateTokens(instruction)-window/10)
	err := cause
	for i, keep := range shortResult {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// About three bytes a token; the second attempt allows for text
		// that is much denser than that.
		transcript := textfmt.TruncateTo(renderMessages(cutToolBlocks(head, keep)), budget*3>>i)
		var resp *llm.Response
		resp, err = a.stream(ctx, s.Provider, llm.Request{
			Model:     s.Model,
			System:    instruction,
			Messages:  []llm.Message{llm.TextMessage(llm.RoleUser, transcript+"\n\nNow.")},
			MaxTokens: out,
			Effort:    s.Effort,
			Schema:    schema,
		}, nil)
		if err == nil {
			return resp, nil
		}
		if !isContextOverflow(err) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("the history does not fit the model's window even shortened: %w", err)
}

// cutToolBlocks copies msgs with each tool call's input and result cut to
// keep bytes.
func cutToolBlocks(msgs []llm.Message, keep int) []llm.Message {
	out := copyMessages(msgs)
	for _, m := range out {
		for j := range m.Blocks {
			switch b := &m.Blocks[j]; b.Type {
			case llm.BlockToolResult:
				b.Text = textfmt.TruncateTo(b.Text, keep)
			case llm.BlockToolUse:
				if len(b.Input) > keep {
					// Only ever read as text here.
					b.Input = json.RawMessage(textfmt.TruncateTo(string(b.Input), keep))
				}
			}
		}
	}
	return out
}
