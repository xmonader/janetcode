package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// looper streams each call's scripted reasoning in 200-character chunks
// before its reply, and stops when the call is cancelled, as a provider
// does. It honours a reasoning tier without keying its cache on it, so
// the retry's tier shows in its requests.
type looper struct {
	fake
	reasoning []string
	streamed  []int
	// cacheKeyed is a provider whose prompt cache keys on the tier, as
	// OpenRouter documents for most models.
	cacheKeyed bool
}

func (*looper) SupportsEffort() bool          { return true }
func (f *looper) EffortOutsideCacheKey() bool { return !f.cacheKeyed }

func (f *looper) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	i := len(f.requests)
	r := ""
	if i < len(f.reasoning) {
		r = f.reasoning[i]
	}
	sent := 0
	defer func() { f.streamed = append(f.streamed, sent) }()
	for sent < len(r) {
		end := min(sent+200, len(r))
		emit(llm.Event{Type: llm.EventThinkingDelta, Text: r[sent:end]})
		sent = end
		if err := ctx.Err(); err != nil {
			f.requests = append(f.requests, req)
			return nil, err
		}
	}
	if i < len(f.responses) && f.responses[i] == nil {
		f.requests = append(f.requests, req)
		return nil, errors.New("looper: this call's reasoning was meant to be cut")
	}
	return f.fake.Stream(ctx, req, emit)
}

// diverseReasoning is n characters of real, non-repeating text: this
// package's own source and the manual, the mix of code and prose a model
// reasons in. It stands for long reasoning that is not a loop.
func diverseReasoning(t *testing.T, n int) string {
	t.Helper()
	var files []string
	for _, glob := range []string{"*.go", "../../docs/manual/*.md"} {
		m, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	sort.Strings(files)
	var b strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		if b.Len() >= n {
			break
		}
	}
	if b.Len() < n {
		t.Fatalf("only %d characters of source to reason with, want %d", b.Len(), n)
	}
	return b.String()[:n]
}

// loopingReasoning is a sane start followed by a model going round the
// same doubt: one paragraph again and again, with the attempt counter
// bumped and its sentences reshuffled, the way a real loop varies.
func loopingReasoning(t *testing.T, prefix, n int) string {
	t.Helper()
	sents := []string{
		"Wait, I need to reconsider the transaction boundary.",
		"If the unit of work commits inside the repository, then the service cannot roll back.",
		"So the service should own the session, and the repository gets it injected.",
		"Let me check how the container resolves scoped services.",
		"Actually the container resolves scoped services per request, so the session is per request.",
		"Hmm, but then a background task has no request scope at all.",
	}
	rng := rand.New(rand.NewSource(1))
	var b strings.Builder
	b.WriteString(diverseReasoning(t, prefix))
	for i := 1; b.Len() < n; i++ {
		rng.Shuffle(len(sents), func(a, c int) { sents[a], sents[c] = sents[c], sents[a] })
		fmt.Fprintf(&b, "Attempt %d. %s\n\n", i, strings.Join(sents, " "))
	}
	return b.String()[:n]
}

func runLooper(t *testing.T, f *looper, setup func(*Agent)) ([]Event, error) {
	t.Helper()
	a, _ := newAgent(t, &f.fake, nil)
	a.Provider = f
	a.UpdateSettings(func(s *Settings) { s.Effort = "high" })
	if setup != nil {
		setup(a)
	}
	var evs []Event
	err := a.Run(context.Background(), "go", func(e Event) { evs = append(evs, e) })
	return evs, err
}

// A reply whose reasoning loops is cut soon after the loop fills the
// window, long before the ceiling; the loop is not kept in the history,
// the half-streamed reply is taken off the screen, and the retry carries
// the note and asks for the lowest tier.
func TestReasoningLoopCutAndRetried(t *testing.T) {
	loop := loopingReasoning(t, 6_000, 90_000)
	f := &looper{
		fake:      fake{responses: []*llm.Response{nil, text("concise answer")}},
		reasoning: []string{loop, ""},
	}
	evs, err := runLooper(t, f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(f.requests))
	}
	if f.streamed[0] > 30_000 {
		t.Fatalf("the looping call streamed %d characters, want it cut soon after the loop filled the window", f.streamed[0])
	}
	if f.streamed[0] < thinkRepeatFloor {
		t.Fatalf("the looping call was cut at %d characters, under the floor", f.streamed[0])
	}
	retry := f.requests[1]
	if got := diagLastText(retry); !strings.Contains(got, "reasoning started repeating itself") {
		t.Fatalf("retry request ends with %q, want the harness note", got)
	}
	for _, m := range retry.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "transaction boundary") {
				t.Fatalf("the runaway reasoning was replayed: %q", b.Text[:min(80, len(b.Text))])
			}
		}
	}
	if f.requests[0].Effort != "high" || retry.Effort != effortFloorTier {
		t.Fatalf("efforts = %q then %q, want high then %q", f.requests[0].Effort, retry.Effort, effortFloorTier)
	}
	discarded := false
	for _, e := range evs {
		discarded = discarded || e.Kind == EvDiscard
	}
	if !discarded {
		t.Fatal("no EvDiscard: the looping reply stays on screen")
	}
	if ns := notices(evs); !strings.Contains(ns, "reasoning kept repeating itself") {
		t.Fatalf("notices = %q, want one saying the reasoning repeated", ns)
	}
}

// The same history looping twice in one turn ends it with a stuck error
// that says why.
func TestReasoningLoopTwiceEndsTurn(t *testing.T) {
	loop := loopingReasoning(t, 2_000, 60_000)
	f := &looper{
		fake:      fake{responses: []*llm.Response{nil, nil, text("never reached")}},
		reasoning: []string{loop, loop, ""},
	}
	evs, err := runLooper(t, f, nil)
	if !errors.Is(err, ErrReasoningLoop) || !errors.Is(err, ErrStuck) {
		t.Fatalf("err = %v, want ErrReasoningLoop (an ErrStuck)", err)
	}
	if got := err.Error(); got != "the model's reasoning kept repeating itself" {
		t.Fatalf("err text = %q, want only the reasoning reason, not the tool-call one", got)
	}
	if len(f.requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(f.requests))
	}
	if ns := notices(evs); !strings.Contains(ns, "turn stopped: the model's reasoning kept repeating itself twice") {
		t.Fatalf("notices = %q", ns)
	}
}

// Long reasoning that does not repeat runs to the end, however long, as
// long as it stays under the ceiling.
func TestDiverseLongReasoningNotCut(t *testing.T) {
	f := &looper{
		fake:      fake{responses: []*llm.Response{text("done")}},
		reasoning: []string{diverseReasoning(t, 95_000)},
	}
	if _, err := runLooper(t, f, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 1 || f.streamed[0] != 95_000 {
		t.Fatalf("calls = %d, streamed = %v; diverse reasoning was cut", len(f.requests), f.streamed)
	}
}

// Every window of real text compresses well above the threshold, so the
// margin is not luck of where the measurements fall.
func TestDiverseWindowsStayAboveRatio(t *testing.T) {
	text := diverseReasoning(t, 400_000)
	w := &thinkWatch{repeat: true}
	lowest := 1.0
	for end := thinkRepeatWindow; end <= len(text); end += thinkRepeatEvery {
		w.window = []byte(text[end-thinkRepeatWindow : end])
		lowest = min(lowest, w.measure())
	}
	if lowest <= 2*thinkRepeatRatio {
		t.Fatalf("a window of real text compressed to %.3f, within twice the threshold %.2f", lowest, thinkRepeatRatio)
	}
}

// The ceiling cuts reasoning that is not repeating but will not end; set
// negative it is off, and the switch turns the repetition check off.
func TestReasoningCeiling(t *testing.T) {
	long := diverseReasoning(t, 50_000)
	f := &looper{
		fake:      fake{responses: []*llm.Response{nil, text("short")}},
		reasoning: []string{long, ""},
	}
	evs, err := runLooper(t, f, func(a *Agent) { a.ReasoningCeiling = 20_000 })
	if err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 || f.streamed[0] > 20_200 {
		t.Fatalf("calls = %d, streamed = %v; want the first cut at the 20k ceiling", len(f.requests), f.streamed)
	}
	if ns := notices(evs); !strings.Contains(ns, "ran past the reasoning ceiling") {
		t.Fatalf("notices = %q", ns)
	}

	loop := loopingReasoning(t, 0, 60_000)
	off := &looper{
		fake:      fake{responses: []*llm.Response{text("done")}},
		reasoning: []string{loop},
	}
	if _, err := runLooper(t, off, func(a *Agent) {
		a.ReasoningCeiling = -1
		a.Off = map[string]bool{"thinkloop": true}
	}); err != nil {
		t.Fatal(err)
	}
	if off.streamed[0] != 60_000 {
		t.Fatalf("streamed %d with both checks off, want all 60000", off.streamed[0])
	}
}

// The watch keeps a bounded window however long the reasoning runs.
func TestThinkWatchWindowBounded(t *testing.T) {
	w := &thinkWatch{repeat: true}
	text := diverseReasoning(t, 200_000)
	for i := 0; i < len(text); i += 300 {
		if err := w.note(llm.Event{Type: llm.EventThinkingDelta, Text: text[i:min(i+300, len(text))]}); err != nil {
			t.Fatalf("diverse text cut at %d: %v", i, err)
		}
	}
	if len(w.window) > 2*thinkRepeatWindow {
		t.Fatalf("window holds %d bytes, want at most %d", len(w.window), 2*thinkRepeatWindow)
	}
}

// The retry after a loop asks for the floor even where moving the tier
// costs a cache read: the session's tier just produced a runaway on this
// history, and a second one ends the turn, which costs more than one
// prompt billed uncached. OpenRouter keys its cache on the tier, and the
// retry there kept "high" and looped again in a live run.
func TestReasoningLoopRetryLowersTheTierEvenWhenTheCacheKeysOnIt(t *testing.T) {
	f := &looper{
		fake:       fake{responses: []*llm.Response{nil, {Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{toolUse("r1", "read_file")}}, StopReason: llm.StopToolUse}, text("concise answer")}},
		reasoning:  []string{loopingReasoning(t, 6_000, 90_000), "", ""},
		cacheKeyed: true,
	}
	if _, err := runLooper(t, f, nil); err != nil {
		t.Fatal(err)
	}
	// The retry and every call after it in the turn stay at the floor:
	// going back to the tier that looped looped again in a live run.
	if len(f.requests) != 3 {
		t.Fatalf("model calls = %d, want 3", len(f.requests))
	}
	for i, r := range f.requests[1:] {
		if r.Effort != effortFloorTier {
			t.Fatalf("call %d after the cut asked for %q, want %q", i+1, r.Effort, effortFloorTier)
		}
	}
}
