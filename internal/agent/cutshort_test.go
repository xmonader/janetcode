package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// stalls answers from its script, then waits for the context to end: a
// model still working when --max-wall-time arrives. atEnd, when set, runs
// once the script is used up.
type stalls struct {
	fake
	atEnd func()
}

func (s *stalls) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	if len(s.requests) < len(s.responses) {
		return s.fake.Stream(ctx, req, emit)
	}
	if s.atEnd != nil {
		s.atEnd()
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// A turn cut off by a deadline never reaches the end-of-turn gates. The
// test it rewrote and what it demonstrated are on record all the same.
func TestDeadlineRecordsTheLedgerAndTheVerdict(t *testing.T) {
	root := ledgerProject(t, totalCheck)
	s := &stalls{fake: fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"tests/check.sh","content":"echo \"1 passed\"\n"}`),
	}}}
	a := ledgerAgent(nil, root, nil)
	a.Provider = s
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var verdicts []string
	err := a.Run(ctx, "make the tests pass", func(e Event) {
		if e.Kind == EvVerdict {
			verdicts = append(verdicts, e.Text)
		}
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if len(verdicts) != 1 {
		t.Errorf("verdicts = %q, want one", verdicts)
	}
	n, ended := 0, false
	for _, e := range a.Log.Events() {
		switch e.Type {
		case session.TypeVerdict:
			n++
			if ended {
				t.Error("the verdict came after the turn's end")
			}
		case session.TypeTurnEnd:
			ended = true
		}
	}
	if n != 1 || !ended {
		t.Errorf("%d verdicts on the log, turn ended %v; want one and an end", n, ended)
	}
	led := lastLedger(t, a)
	if len(led.TestsModified) != 1 || led.TestsModified[0] != "tests/check.sh" {
		t.Errorf("ledger = %+v, want the rewritten test", led)
	}
	if !strings.Contains(led.ReplaySkipped, "cut short") || led.SentBack || led.ReplayFailed {
		t.Errorf("ledger = %+v, want a skipped replay and nothing sent back", led)
	}
}

// A person's interrupt is not the end of the work: no verdict is given.
func TestInterruptRecordsNoVerdict(t *testing.T) {
	root := ledgerProject(t, totalCheck)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &stalls{atEnd: cancel, fake: fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"calc.sh","content":"total() { echo 41; }\n"}`),
	}}}
	a := ledgerAgent(nil, root, nil)
	a.Provider = s
	err := a.Run(ctx, "fix the total", func(e Event) {
		if e.Kind == EvVerdict {
			t.Errorf("verdict after an interrupt: %s", e.Text)
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the interrupt", err)
	}
	if foldLedger(a.Log.Events(), a.turnN) != nil {
		t.Error("an interrupted turn left a ledger")
	}
}

// The tool-call limit says why the turn stopped. The record made after it
// must not put a green verdict on top.
func TestALimitKeepsItsOwnVerdict(t *testing.T) {
	root := ledgerProject(t, totalCheck)
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "write_file", `{"path":"calc.sh","content":"total() { echo 42; }\n"}`),
		toolCall("t2", "bash", `{"command":"sh tests/check.sh"}`),
		toolCall("t3", "bash", `{"command":"echo more"}`),
		text("summary"),
	}}
	a := ledgerAgent(f, root, nil)
	a.MaxToolCalls = 2
	var verdicts []string
	if err := a.Run(context.Background(), "go", func(e Event) {
		if e.Kind == EvVerdict {
			verdicts = append(verdicts, e.Text)
		}
	}); err == nil {
		t.Fatal("the run went past its limit")
	}
	if len(verdicts) != 1 || !strings.Contains(verdicts[0], "tool-call limit") {
		t.Errorf("verdicts = %q", verdicts)
	}
}
