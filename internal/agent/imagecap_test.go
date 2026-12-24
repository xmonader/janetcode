package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

func imageBlock(i int) llm.Block {
	return llm.Block{Type: llm.BlockImage, MediaType: "image/png", Data: fmt.Sprintf("img%d", i)}
}

func imageHistory(n int) []llm.Message {
	var msgs []llm.Message
	for i := range n {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{imageBlock(i), {Type: llm.BlockText, Text: "see"}}},
			llm.TextMessage(llm.RoleAssistant, "seen"))
	}
	return msgs
}

func TestImageCapInBatches(t *testing.T) {
	a := &Agent{}
	for _, tc := range []struct{ images, sent int }{{3, 3}, {100, 100}, {101, 51}, {150, 100}, {151, 51}} {
		msgs := imageHistory(tc.images)
		out := a.capImages(msgs, "m")
		if got := countImages(out); got != tc.sent {
			t.Errorf("%d images: %d sent, want %d", tc.images, got, tc.sent)
		}
		if countImages(msgs) != tc.images {
			t.Errorf("%d images: the history was changed", tc.images)
		}
		if session.DigestMessages(out) != session.DigestMessages(a.capImages(imageHistory(tc.images), "m")) {
			t.Errorf("%d images: not the same request twice", tc.images)
		}
	}
	out := a.capImages(imageHistory(101), "m")
	if b := out[0].Blocks[0]; b.Type != llm.BlockText || !strings.Contains(b.Text, "image not sent") {
		t.Fatalf("oldest image: %+v", b)
	}
	a.Off = map[string]bool{"imagecap": true}
	if got := countImages(a.capImages(imageHistory(101), "m")); got != 101 {
		t.Fatalf("switched off: %d", got)
	}
}

func TestImageCapKeepsTheUsersMessage(t *testing.T) {
	// The prompt holds more than a tool loop's screenshots after it.
	msgs := []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{imageBlock(0), {Type: llm.BlockText, Text: "match this"}}},
	}
	for i := 1; i <= 120; i++ {
		id := fmt.Sprint("t", i)
		r := llm.ToolResultMessage(llm.ToolResult(id, "shot", false))
		r.Blocks = append(r.Blocks, imageBlock(i))
		msgs = append(msgs, llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "shot"}}}, r)
	}
	msgs = append(msgs, llm.Message{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: "[harness] go on", Synthetic: true}}})
	out := (&Agent{}).capImages(msgs, "m")
	if out[0].Blocks[0].Type != llm.BlockImage {
		t.Fatal("the user's image was left out")
	}
	if out[2].Blocks[1].Type == llm.BlockImage {
		t.Fatal("the oldest screenshot was sent")
	}
}

func TestStatedImageLimitIsKept(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, text("ok")},
		errs: []error{statusErr{status: 400, msg: "At most 2 image(s) may be provided in one request."}}}
	a, _ := newAgent(t, f, nil)
	a.Messages = imageHistory(3)
	if err := a.RunBlocks(context.Background(), []llm.Block{imageBlock(9), {Type: llm.BlockText, Text: "look"}}, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("requests: %d", len(f.requests))
	}
	sent := f.requests[1].Messages
	if n := countImages(sent); n > 2 || countImages(sent[len(sent)-1:]) != 1 {
		t.Fatalf("sent %d images", n)
	}
	if countImages(a.Messages) != 4 {
		t.Fatalf("the history lost images: %d", countImages(a.Messages))
	}
}

// A limit the user's own message exceeds is the refused-image case.
func TestStatedImageLimitUnderThePrompt(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, text("ok")},
		errs: []error{statusErr{status: 400, msg: "At most 1 image(s) may be provided in one request."}}}
	a, _ := newAgent(t, f, nil)
	if err := a.RunBlocks(context.Background(), []llm.Block{imageBlock(1), imageBlock(2)}, nil); err != nil {
		t.Fatal(err)
	}
	if countImages(f.requests[1].Messages) != 0 {
		t.Fatal("the refused images were sent again")
	}
}
