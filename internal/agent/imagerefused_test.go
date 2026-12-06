package agent

import (
	"context"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func seedImage(a *Agent) {
	a.Messages = []llm.Message{{Role: llm.RoleUser, Blocks: []llm.Block{
		{Type: llm.BlockImage, MediaType: "image/png", Data: "AAAA"}}}}
}

func keepsImage(a *Agent) bool {
	for _, m := range a.Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockImage {
				return true
			}
		}
	}
	return false
}

func TestRefusedImageIsReplacedAndRetried(t *testing.T) {
	f := &fake{responses: []*llm.Response{nil, text("ok")},
		errs: []error{statusErr{status: 400, msg: "invalid image: cannot decode"}}}
	a, _ := newAgent(t, f, nil)
	seedImage(a)
	evs, emit := collect()
	if err := a.Run(context.Background(), "look", emit); err != nil {
		t.Fatal(err)
	}
	if keepsImage(a) || len(f.requests) != 2 {
		t.Fatalf("image kept or no retry: requests=%d", len(f.requests))
	}
	m := a.Messages[0]
	if m.Blocks[len(m.Blocks)-1].Text != "look" {
		t.Fatalf("user text lost: %+v", m.Blocks)
	}
	noticed := false
	for _, e := range *evs {
		noticed = noticed || (e.Kind == EvNotice && len(e.Text) > 0)
	}
	if !noticed {
		t.Fatal("no notice")
	}
}

func TestRefusedWithoutImageKeepsOldBehaviour(t *testing.T) {
	f := &fake{errs: []error{statusErr{status: 400, msg: "bad request"}}}
	a, _ := newAgent(t, f, nil)
	_, emit := collect()
	if err := a.Run(context.Background(), "hi", emit); err == nil {
		t.Fatal("want error")
	}
	if len(f.requests) != 1 || len(a.Messages) != 1 || a.Messages[0].Text() != "hi" {
		t.Fatalf("requests=%d messages=%+v", len(f.requests), a.Messages)
	}
}

func TestOverflowWithImageIsLeftAlone(t *testing.T) {
	f := &fake{errs: []error{statusErr{status: 400, msg: "maximum context length exceeded: prompt is too long"}}}
	a, _ := newAgent(t, f, nil)
	seedImage(a)
	_, emit := collect()
	if err := a.Run(context.Background(), "look", emit); err == nil {
		t.Fatal("want error")
	}
	if !keepsImage(a) {
		t.Fatal("image dropped on an overflow")
	}
}

func TestUnrelatedRefusalWithImageKeepsIt(t *testing.T) {
	f := &fake{errs: []error{statusErr{status: 400, msg: "unknown model: foo-1"}}}
	a, _ := newAgent(t, f, nil)
	seedImage(a)
	_, emit := collect()
	if err := a.Run(context.Background(), "look", emit); err == nil {
		t.Fatal("want error")
	}
	if !keepsImage(a) || len(f.requests) != 1 {
		t.Fatalf("image dropped or retried on an unrelated 400: requests=%d", len(f.requests))
	}
}
