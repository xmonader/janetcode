package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

var tooLong = statusErr{status: 400, msg: "prompt is too long: 60000 tokens > 32768 maximum"}

// wideHistory is one that a 32k model cannot replay: tool results alone are
// past its window.
func wideHistory(f llm.Provider) *Agent {
	a := &Agent{Provider: f, Tools: tool.NewRegistry(tool.ReadFile{}), Model: "m"}
	a.ContextWindow = 32_768
	a.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, "the goal: fix the parser")}
	for i := 0; i < 8; i++ {
		id := string(rune('a' + i))
		a.Messages = append(a.Messages,
			llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "read_file", Input: []byte(`{"path":"` + id + `.go"}`)}}},
			llm.ToolResultMessage(llm.ToolResult(id, strings.Repeat("line of code\n", 3000)+"END-"+id, false)))
	}
	a.Messages = append(a.Messages, llm.TextMessage(llm.RoleAssistant, "read them all"))
	return a
}

// A summary request that does not fit is made again from a bounded
// transcript with no tools, is billed, says so, and leaves the archive
// with the whole history.
func TestSummaryFallsBackToAShortenedTranscript(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, text(`{"next":["note"]}`)}, errs: []error{tooLong}}
	a := wideHistory(f)
	a.Off = map[string]bool{"prune": true, "workingset": true}
	archive := NewArchive(t.TempDir())
	a.Archive = archive
	evs, emit := collect()
	if err := a.ForceCompact(context.Background(), emit); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("%d requests", len(f.requests))
	}
	short := f.requests[1]
	body := short.Messages[0].Text()
	if len(short.Tools) != 0 || len(short.Messages) != 1 || len(body) > 3*32_768 || !strings.Contains(body, "the goal: fix the parser") {
		t.Fatalf("tools %d, messages %d, %d bytes", len(short.Tools), len(short.Messages), len(body))
	}
	if short.MaxTokens != 4096 {
		t.Fatalf("max_tokens %d", short.MaxTokens)
	}
	if a.Usage.InputTokens != 1 {
		t.Fatalf("usage %+v", a.Usage)
	}
	var said bool
	for _, e := range *evs {
		said = said || e.Kind == EvNotice && strings.Contains(e.Text, "shortened transcript")
	}
	if !said || !strings.Contains(a.Messages[0].Text(), "note") {
		t.Fatalf("notice %v, note %q", said, a.Messages[0].Text())
	}
	var whole string
	for _, e := range archive.List() {
		_, b, err := archive.Get(e.ID)
		if err != nil {
			t.Fatal(err)
		}
		whole += b
	}
	// The last result stays in the history, in the kept tail.
	if len(whole) < 7*3000*len("line of code\n") || !strings.Contains(whole, "END-g") {
		t.Fatalf("the archive holds %d bytes", len(whole))
	}
}

// The whole path: a refused turn, a refused summary request, the shortened
// one, and the turn's request again.
func TestSmallerModelCompactsAfterARefusedTurn(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, nil, text(`{"next":["note"]}`), text("done")},
		errs: []error{tooLong, tooLong}}
	a := wideHistory(f)
	a.Off = map[string]bool{"prune": true, "workingset": true, "compactskip": true}
	a.CompactAt = 1_000_000
	if err := a.Run(context.Background(), "go on", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 4 || a.Messages[len(a.Messages)-1].Text() != "done" {
		t.Fatalf("%d requests", len(f.requests))
	}
}

// The attempts are bounded, and each is smaller than the one before.
func TestShortenedSummaryGivesUp(t *testing.T) {
	f := &fake{errs: []error{tooLong, tooLong, tooLong, tooLong}}
	a := wideHistory(f)
	before := len(a.Messages)
	err := a.ForceCompact(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "even shortened") || len(f.requests) != 3 || len(a.Messages) != before {
		t.Fatalf("err %v after %d requests, %d messages", err, len(f.requests), len(a.Messages))
	}
	if first, second := len(f.requests[1].Messages[0].Text()), len(f.requests[2].Messages[0].Text()); second >= first {
		t.Fatalf("%d then %d bytes", first, second)
	}
}

// A summary request with room for its input but not for max_tokens is sent
// again as it was, tools and all, with less of it.
func TestSummaryShrinksMaxTokensFirst(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, text(`{"next":["note"]}`)},
		errs: []error{statusErr{status: 400, msg: anthropicNoRoom}}}
	a := wideHistory(f)
	a.MaxTokens = 21333
	if err := a.ForceCompact(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 || len(f.requests[1].Tools) != 1 || f.requests[1].MaxTokens != 10760 {
		t.Fatalf("%d requests, tools %d, max_tokens %d", len(f.requests), len(f.requests[1].Tools), f.requests[1].MaxTokens)
	}
}

func TestCancelDuringTheShortenedSummary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fake{errs: []error{tooLong}}
	a := wideHistory(cancelOnSecond{f, cancel})
	before := len(a.Messages)
	if err := a.ForceCompact(ctx, nil); !errors.Is(err, context.Canceled) || len(f.requests) != 2 || len(a.Messages) != before {
		t.Fatalf("err %v after %d requests", err, len(f.requests))
	}
}
