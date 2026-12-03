package agent

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// A genuine 65k-character block was seen in real use, and high effort
// can run well past it: the default ceiling must not cut 200k of text
// that is not repeating.
func TestDefaultReasoningCeilingSparesLongGenuineReasoning(t *testing.T) {
	f := &looper{
		fake:      fake{responses: []*llm.Response{text("done")}},
		reasoning: []string{diverseReasoning(t, 200_000)},
	}
	if _, err := runLooper(t, f, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 1 || f.streamed[0] != 200_000 {
		t.Fatalf("calls = %d, streamed = %v; the default ceiling cut long reasoning", len(f.requests), f.streamed)
	}
}

// The tokens a call streamed before the harness cut it were generated and
// billed, so the session total and the cost must include them even
// though the call returns no usage frame.
func TestCutReasoningCallIsBilled(t *testing.T) {
	f := &looper{
		fake:      fake{responses: []*llm.Response{nil, text("short")}},
		reasoning: []string{diverseReasoning(t, 50_000), ""},
	}
	var a *Agent
	if _, err := runLooper(t, f, func(ag *Agent) { a = ag; ag.ReasoningCeiling = 20_000 }); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("calls = %d, want the first cut", len(f.requests))
	}
	got := a.Usage.ReasoningTokens
	if got < 3_000 {
		t.Fatalf("reasoning tokens billed = %d, want an estimate of the ~20k characters the cut call streamed", got)
	}
}
