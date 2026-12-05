package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

func TestMeterLineFormats(t *testing.T) {
	got := meterLine(7, 41_200, 128_000, 0.84, true, 6*time.Minute+12*time.Second)
	want := "[harness] step 7 | context 41k of 128k tokens (32%) | $0.84 so far | 6.2 min into this turn"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// Unknown window and unpriced model: left out, never shown as zero.
	got = meterLine(1, 900, 0, 0, false, 0)
	want = "[harness] step 1 | context 900 tokens | 0.0 min into this turn"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// The model reads the meter in the next request, after the tool results
// and outside them, and only when the meter is on.
func TestMeterReachesTheNextRequest(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := &fake{responses: []*llm.Response{
			toolCall("t1", "read_file", `{"path":"a.txt"}`),
			text("done"),
		}}
		a, _ := newAgent(t, f, nil)
		a.ContextMeter = on
		if err := a.Run(context.Background(), "read a.txt", func(Event) {}); err != nil {
			t.Fatal(err)
		}
		msgs := f.requests[1].Messages
		last := msgs[len(msgs)-1]
		var res, meter string
		for _, b := range last.Blocks {
			switch b.Type {
			case llm.BlockToolResult:
				res = b.Text
			case llm.BlockText:
				meter = b.Text
			}
		}
		if res != "1\talpha\n" {
			t.Fatalf("on=%v: tool result changed: %q", on, res)
		}
		has := strings.HasPrefix(meter, "[harness] step ") && strings.HasSuffix(meter, " min into this turn")
		if has != on {
			t.Fatalf("on=%v: meter present=%v: %q", on, has, meter)
		}
	}
}

// A repeated read still folds to a stand-in with the meter on: the meter
// must not change the result text dedup compares.
func TestMeterKeepsReadDedup(t *testing.T) {
	f := &fake{responses: []*llm.Response{
		toolCall("t1", "read_file", `{"path":"a.txt"}`),
		toolCall("t2", "read_file", `{"path":"a.txt"}`),
		text("done"),
	}}
	a, _ := newAgent(t, f, nil)
	a.ContextMeter = true
	if err := a.Run(context.Background(), "read a.txt twice", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.requests[2].Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult && b.ToolUseID == "t2" && !strings.Contains(b.Text, "repeat of call t1") {
				t.Fatalf("second read not deduplicated: %q", b.Text)
			}
		}
	}
}
