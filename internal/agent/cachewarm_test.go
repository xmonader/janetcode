package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

// warmFake is a scripted provider that can also warm its cache.
type warmFake struct {
	fake
	warms atomic.Int32
	last  atomic.Value // llm.Request
}

func (w *warmFake) WarmCache(_ context.Context, req llm.Request) (llm.Usage, error) {
	w.warms.Add(1)
	w.last.Store(req)
	return llm.Usage{InputTokens: 2, CacheReadTokens: 1000, OutputTokens: 1}, nil
}

// napTool runs for d (or until its context ends).
type napTool struct{ d time.Duration }

func (napTool) Name() string            { return "nap" }
func (napTool) Description() string     { return "sleeps" }
func (napTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (napTool) Mutating() bool          { return false }
func (n napTool) Run(ctx context.Context, _ json.RawMessage) (string, error) {
	select {
	case <-time.After(n.d):
	case <-ctx.Done():
	}
	return "done", nil
}

func warmAgent(f *warmFake, every, nap time.Duration) *Agent {
	return &Agent{Provider: f, Tools: tool.NewRegistry(napTool{nap}), System: "sys", Model: "m", CacheWarm: every}
}

func TestCacheWarmSentWhileToolRunsAndCappedPerTurn(t *testing.T) {
	f := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
	a := warmAgent(f, 20*time.Millisecond, 500*time.Millisecond)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if n := f.warms.Load(); n != cacheWarmMaxPerTurn {
		t.Fatalf("warms = %d, want the cap of %d", n, cacheWarmMaxPerTurn)
	}
	req := f.last.Load().(llm.Request)
	first := f.requests[0]
	if req.System != first.System || req.Model != first.Model || len(req.Tools) != len(first.Tools) || len(req.Messages) != len(first.Messages) {
		t.Fatalf("warm prefix differs from the request it warms: %+v vs %+v", req, first)
	}
	// Billed: three warms of 2 input / 1 output on top of the two real calls.
	if a.Usage.CacheReadTokens != 3000 || a.Usage.InputTokens != 2+3*2 {
		t.Fatalf("usage = %+v", a.Usage)
	}
}

func TestCacheWarmNotSentWhenToolIsQuickOrWarmingOff(t *testing.T) {
	for name, every := range map[string]time.Duration{"fast tool": time.Hour, "off": 0} {
		f := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
		a := warmAgent(f, every, 30*time.Millisecond)
		if err := a.Run(context.Background(), "go", nil); err != nil {
			t.Fatal(err)
		}
		if n := f.warms.Load(); n != 0 {
			t.Fatalf("%s: warms = %d", name, n)
		}
	}
}

func TestCacheWarmStopsWhenToolFinishesAndOnCancel(t *testing.T) {
	f := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
	a := warmAgent(f, 10*time.Millisecond, 60*time.Millisecond)
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	n := f.warms.Load()
	time.Sleep(80 * time.Millisecond)
	if f.warms.Load() != n {
		t.Fatal("a warm was sent after the tool finished")
	}

	// A cancelled context ends the warmer with the tool.
	f2 := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
	a2 := warmAgent(f2, 10*time.Millisecond, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { a2.Run(ctx, "go", nil); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not end on cancel")
	}
	m := f2.warms.Load()
	time.Sleep(50 * time.Millisecond)
	if f2.warms.Load() != m {
		t.Fatal("warms continued after cancel")
	}
}

// A provider that cannot warm is never asked to.
func TestCacheWarmSkippedForProviderWithoutIt(t *testing.T) {
	f := &fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(napTool{50 * time.Millisecond}), Model: "m", CacheWarm: time.Millisecond}
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if a.Usage.InputTokens != 2 {
		t.Fatalf("usage = %+v", a.Usage)
	}
}

// longLived is a warmable provider whose cache outlives any warm interval:
// a one-hour cache_ttl, or another server's own cache.
type longLived struct{ *warmFake }

func (longLived) CacheLifetime() time.Duration { return time.Hour }

func TestCacheWarmSkippedWhenTheCacheLivesAnHour(t *testing.T) {
	f := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
	a := warmAgent(f, time.Millisecond, 50*time.Millisecond)
	a.Provider = longLived{f}
	if err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatal(err)
	}
	if n := f.warms.Load(); n != 0 {
		t.Fatalf("warms = %d", n)
	}
}

// Warms count against --max-cost, and none is bought once it is reached.
func TestCacheWarmStopsAtMaxCost(t *testing.T) {
	f := &warmFake{fake: fake{responses: []*llm.Response{toolCall("t1", "nap", `{}`), text("ok")}}}
	a := warmAgent(f, 20*time.Millisecond, 300*time.Millisecond)
	// A warm reads 1000 cached tokens: $1 at this price, the cap.
	a.Price = &llm.Price{CacheRead: 1000}
	a.SetMaxCost(1)
	err := a.Run(context.Background(), "go", nil)
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v, want the budget", err)
	}
	if n := f.warms.Load(); n != 1 {
		t.Fatalf("warms = %d, want the one that reached the cap", n)
	}
}
