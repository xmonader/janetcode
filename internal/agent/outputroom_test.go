package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

const anthropicNoRoom = "input length and `max_tokens` exceed context limit: 188240 + 21333 > 200000, decrease input length or `max_tokens` and try again"

func roomAgent(f llm.Provider) *Agent {
	a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
	a.MaxTokens, a.CompactAt = 21333, 190_000
	a.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, strings.Repeat("x", 4000)), llm.TextMessage(llm.RoleAssistant, "old")}
	return a
}

// The request is sent again with a smaller max_tokens: nothing is
// summarised, compact_at stays, and later calls do not ask for the refused
// amount again.
func TestNoRoomForReplyShrinksMaxTokens(t *testing.T) {
	for name, c := range map[string]struct {
		msg  string
		max  int
		want int
	}{
		"anthropic": {anthropicNoRoom, 21333, 200000 - 188240 - 1000},
		"openai":    {"This model's maximum context length is 128000 tokens. However, you requested 130000 tokens (100000 in the messages, 30000 in the completion). Please reduce the length of the messages or completion.", 30000, 128000 - 100000 - 640},
		"vllm":      {"'max_tokens' or 'max_completion_tokens' is too large: 8192. This model's maximum context length is 32768 tokens and your request has 26000 input tokens (8192 > 32768 - 26000). None", 8192, 32768 - 26000 - 163},
		"tgi":       {"Input validation error: `inputs` tokens + `max_new_tokens` must be <= 16384. Given: 12000 `inputs` tokens and 8192 `max_new_tokens`", 8192, 16384 - 12000 - 81},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{responses: []*llm.Response{nil, text("one"), text("two")},
				errs: []error{statusErr{status: 400, msg: c.msg}}}
			a := roomAgent(f)
			a.MaxTokens = c.max
			evs, emit := collect()
			if err := a.Run(context.Background(), "q1", emit); err != nil {
				t.Fatal(err)
			}
			if len(f.requests) != 2 || f.requests[0].MaxTokens != c.max || f.requests[1].MaxTokens != c.want {
				t.Fatalf("requests: %d, max_tokens %d", len(f.requests), f.requests[len(f.requests)-1].MaxTokens)
			}
			if a.CompactAt != 190_000 || len(a.Messages) != 4 {
				t.Fatalf("compact_at %d, %d messages", a.CompactAt, len(a.Messages))
			}
			var said bool
			for _, e := range *evs {
				said = said || e.Kind == EvNotice && strings.Contains(e.Text, "max_tokens were over")
				if e.Kind == EvCompacted {
					t.Fatal("compacted")
				}
			}
			if !said {
				t.Fatal("no notice")
			}
			// The next turn's history is small by estimate, but the
			// refused figure is not asked for unless it now fits.
			a.lastInputTokens, a.lastInputMsgs = a.outRoom.input, len(a.Messages)
			if err := a.Run(context.Background(), "q2", nil); err != nil {
				t.Fatal(err)
			}
			if got := f.requests[2].MaxTokens; got > c.want || got < outputFloor(a.outRoom.window) {
				t.Fatalf("later max_tokens = %d, want at most %d", got, c.want)
			}
		})
	}
}

// Too little room, a message without exact numbers, or a smaller limit
// that is refused as well: compaction, as before.
func TestNoRoomForReplyStillCompacts(t *testing.T) {
	overflow := func(msg string) error { return statusErr{status: 400, msg: msg} }
	for name, errs := range map[string][]error{
		"under the floor": {overflow("input length and `max_tokens` exceed context limit: 198000 + 21333 > 200000, decrease input length or `max_tokens` and try again")},
		"lower bound":     {overflow("This model's maximum context length is 200000 tokens. However, you requested 21333 output tokens and your prompt contains at least 178668 input tokens.")},
		"retry refused":   {overflow(anthropicNoRoom), overflow("`max_tokens` must be greater than `thinking.budget_tokens`")},
		"retry overflows": {overflow(anthropicNoRoom), overflow("prompt is too long: 210000 tokens > 200000 maximum")},
	} {
		t.Run(name, func(t *testing.T) {
			responses := make([]*llm.Response, len(errs))
			responses = append(responses, text(`{"next":["note"]}`), text("done"))
			f := &fake{responses: responses, errs: errs}
			a := roomAgent(f)
			a.Messages[0] = llm.TextMessage(llm.RoleUser, strings.Repeat("x", 40_000))
			evs, emit := collect()
			if err := a.Run(context.Background(), "q", emit); err != nil {
				t.Fatal(err)
			}
			compacted := false
			for _, e := range *evs {
				compacted = compacted || e.Kind == EvCompacted
			}
			if !compacted || len(f.requests) != len(errs)+2 {
				t.Fatalf("compacted %v after %d requests", compacted, len(f.requests))
			}
		})
	}
}

// cancelOnSecond cancels the turn while the resent request is out.
type cancelOnSecond struct {
	*fake
	cancel context.CancelFunc
}

func (c cancelOnSecond) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	if len(c.fake.requests) == 1 {
		c.cancel()
		c.fake.requests = append(c.fake.requests, req)
		return nil, ctx.Err()
	}
	return c.fake.Stream(ctx, req, emit)
}

func TestCancelDuringTheResendStopsTheTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fake{errs: []error{statusErr{status: 400, msg: anthropicNoRoom}}}
	a := roomAgent(cancelOnSecond{f, cancel})
	err := a.Run(ctx, "q", nil)
	if !errors.Is(err, context.Canceled) || len(f.requests) != 2 {
		t.Fatalf("err %v after %d requests", err, len(f.requests))
	}
}
