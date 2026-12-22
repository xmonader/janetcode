package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

func TestFallbackChainIsCappedAndDeduped(t *testing.T) {
	got := FallbackChain([]string{" b ", "b", "a", "", "c", "d", "m"}, "m")
	if want := []string{"b", "a", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("chain = %v, want %v", got, want)
	}
	if got := FallbackChain([]string{"m"}, "m"); len(got) != 0 {
		t.Fatalf("the model in use is not a fallback: %v", got)
	}
}

func TestWorthFallback(t *testing.T) {
	yes := []string{
		"insufficient_quota: you have run out",
		"rate limit reached for requests",
		"server error 503",
		"Overloaded (HTTP 529)",
		"http 429: too many requests",
	}
	for _, s := range yes {
		if !worthFallback(errors.New(s)) {
			t.Errorf("%q should be worth a fallback", s)
		}
	}
	no := []string{
		"http 400: unknown parameter foo",
		"prompt is too long: 210000 tokens > 200000 maximum",
		"context canceled",
		"tool call has invalid JSON arguments",
	}
	for _, s := range no {
		if worthFallback(errors.New(s)) {
			t.Errorf("%q should not be worth a fallback", s)
		}
	}
	// A cancellation or deadline is never worth a fallback, however a
	// provider wrapped it and whatever else its message says.
	for _, err := range []error{
		context.Canceled,
		fmt.Errorf("server error 503: %w", context.Canceled),
		fmt.Errorf("rate limit reached: %w", fmt.Errorf("stream: %w", context.DeadlineExceeded)),
	} {
		if worthFallback(err) {
			t.Errorf("%v should not be worth a fallback", err)
		}
	}
}

func TestFallbackRunsOnTheNextModel(t *testing.T) {
	f := &fake{
		errs:      []error{errors.New("insufficient_quota: this plan is exhausted")},
		responses: []*llm.Response{nil, text("done on the other model")},
	}
	a, _ := newAgent(t, f, nil)
	a.Fallbacks = []string{"backup-model"}
	evs, emit := collect()
	if err := a.Run(context.Background(), "hi", emit); err != nil {
		t.Fatal(err)
	}
	if f.requests[1].Model != "backup-model" {
		t.Fatalf("second call went to %q", f.requests[1].Model)
	}
	if a.Model != "backup-model" {
		t.Fatalf("the session stayed on %q; the quota will still be out", a.Model)
	}
	var sawDiscard, sawNotice bool
	for _, e := range *evs {
		switch {
		case e.Kind == EvDiscard:
			sawDiscard = true
		case e.Kind == EvNotice && strings.Contains(e.Text, "falling back to backup-model"):
			sawNotice = true
		}
	}
	if !sawDiscard {
		t.Fatal("the failed attempt's partial stream was not discarded")
	}
	if !sawNotice {
		t.Fatal("nothing said the turn was falling back")
	}
	// A run that only finished because of the fallback is a run the
	// harness rescued, and the counters say so.
	if st := a.Stats(); st.Fallbacks != 1 || st.Saves() != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestFallbackTriesEachInTurnAndReportsTheLast(t *testing.T) {
	f := &fake{errs: []error{
		errors.New("http 503 service unavailable"),
		errors.New("http 503 service unavailable"),
		errors.New("http 503 service unavailable"),
	}}
	a, _ := newAgent(t, f, nil)
	a.Fallbacks = []string{"b", "c"}
	err := a.Run(context.Background(), "hi", func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v", err)
	}
	if len(f.requests) != 3 {
		t.Fatalf("%d calls, want the model and both fallbacks", len(f.requests))
	}
}

func TestNoFallbackForAnErrorEveryModelShares(t *testing.T) {
	f := &fake{errs: []error{errors.New("http 400: bad request")}}
	a, _ := newAgent(t, f, nil)
	a.Fallbacks = []string{"b"}
	if err := a.Run(context.Background(), "hi", func(Event) {}); err == nil {
		t.Fatal("want the original error")
	}
	if len(f.requests) != 1 {
		t.Fatalf("%d calls: a bad request must not be retried elsewhere", len(f.requests))
	}
}

func TestFallbackRoutesToAnotherProvider(t *testing.T) {
	other := &fake{responses: []*llm.Response{text("hello from elsewhere")}}
	f := &fake{errs: []error{errors.New("quota exceeded")}}
	a, _ := newAgent(t, f, nil)
	a.Fallbacks = []string{"elsewhere/model"}
	a.Route = func(name string) (llm.Provider, string, error) { return other, "resolved-" + name, nil }
	if err := a.Run(context.Background(), "hi", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if len(other.requests) != 1 || other.requests[0].Model != "resolved-elsewhere/model" {
		t.Fatalf("other provider saw %+v", other.requests)
	}
	if a.Provider != llm.Provider(other) {
		t.Fatal("the session did not move to the provider that worked")
	}
}

// statusErr is a provider error that carries its status and the server's
// whole text, the way both providers' errors do.
type statusErr struct {
	status int
	msg    string
	detail string
}

func (e statusErr) Error() string            { return e.msg }
func (e statusErr) HTTPStatus() int          { return e.status }
func (e statusErr) RetryHint() time.Duration { return 0 }
func (e statusErr) ErrorDetail() string      { return e.detail }

// A transport failure is judged by its error value, not its words: none
// of these says "rate limit" or carries a status, and all of them used to
// end the run although another model on another endpoint could answer.
// A stream error still stamped 200 is judged by its words, as before.
func TestWorthFallbackReadsTransportFailuresByType(t *testing.T) {
	yes := []error{
		fmt.Errorf("openai: %w", &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}),
		fmt.Errorf("anthropic: %w", &net.DNSError{Err: "no such host", Name: "api.example"}),
		fmt.Errorf("call: %w", llm.ErrStreamWatchdog),
		llm.Truncate(errors.New("openai: stream ended without finish_reason")),
		fmt.Errorf("read: %w", syscall.ECONNRESET),
	}
	for _, err := range yes {
		if !worthFallback(err) {
			t.Errorf("%v should be worth a fallback", err)
		}
	}
	if worthFallback(statusErr{200, "the model produced invalid output", ""}) {
		t.Error("an untyped in-stream error with no telling words was taken for a fallback")
	}
	if !worthFallback(statusErr{200, "Overloaded", "overloaded"}) {
		t.Error("the last-resort reading of words is gone")
	}
}

// An error with a status is judged by the status and the whole server
// text, not by the display copy, which is cut short.
func TestWorthFallbackReadsTheStatusAndWholeText(t *testing.T) {
	long := strings.Repeat("x", 400)
	cases := []struct {
		err  statusErr
		want bool
	}{
		{statusErr{400, "http 400: " + long[:290], "http 400: " + long + " insufficient balance"}, true},
		{statusErr{402, "Payment Required", ""}, true},
		{statusErr{503, "unavailable", ""}, true},
		{statusErr{400, "http 400: max_tokens exceeds your credits limit? no: bad param", ""}, false},
		{statusErr{401, "rate limit key invalid", ""}, false},
		{statusErr{403, "The free allocated quota is exhausted", ""}, true},
	}
	for _, c := range cases {
		if got := worthFallback(fmt.Errorf("openai: %w", c.err)); got != c.want {
			t.Errorf("%d %.40q: worthFallback = %v, want %v", c.err.status, c.err.msg, got, c.want)
		}
	}
}

// A fallback moves the session to another model, and the session's price
// has to move with it: Settings.Price is what PriceOf answers for the
// session model, so leaving the old one there billed every call on the
// fallback at the rate of the model it replaced — in /cost, /usage and
// the --max-cost ceiling alike.
func TestFallbackRepricesTheSessionForTheModelItMovedTo(t *testing.T) {
	big := text("done on the other model")
	big.Usage = llm.Usage{InputTokens: 1_000_000}
	f := &fake{
		errs:      []error{errors.New("insufficient_quota: this plan is exhausted")},
		responses: []*llm.Response{nil, big},
	}
	a, _ := newAgent(t, f, nil)
	a.Price = &llm.Price{Input: 100}
	a.Prices = func(model string) *llm.Price {
		switch model {
		case "m":
			return &llm.Price{Input: 100}
		case "backup-model":
			return &llm.Price{Input: 1}
		}
		return nil
	}
	a.Fallbacks = []string{"backup-model"}
	_, emit := collect()
	if err := a.Run(context.Background(), "hi", emit); err != nil {
		t.Fatal(err)
	}
	usd, _, _, ok := a.SessionCost()
	if !ok || usd != 1 {
		t.Fatalf("session cost = %v (ok=%v), want $1: a million tokens at the fallback's $1/M", usd, ok)
	}
}

// The context window moves with the model too: it sizes compaction and
// the oversized-output guard, and a fallback from a 1M model to a 32k
// one that kept the 1M window compacted far too late.
func TestFallbackTakesTheWindowOfTheModelItMovedTo(t *testing.T) {
	f := &fake{
		errs:      []error{errors.New("insufficient_quota: this plan is exhausted")},
		responses: []*llm.Response{nil, text("done on the other model")},
	}
	a, _ := newAgent(t, f, nil)
	a.ContextWindow = 1_000_000
	a.Windows = func(model string) int {
		if model == "backup-model" {
			return 32_000
		}
		return 1_000_000
	}
	a.Fallbacks = []string{"backup-model"}
	if err := a.Run(context.Background(), "hi", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if got := a.Settings().ContextWindow; got != 32_000 {
		t.Fatalf("window after the fallback = %d, want the fallback's 32000", got)
	}
}

// ctxProvider records whether each call was marked as having a stand-in.
type ctxProvider struct {
	marked []bool
	fail   int
}

func (p *ctxProvider) Name() string { return "ctx" }
func (p *ctxProvider) Stream(ctx context.Context, _ llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	p.marked = append(p.marked, llm.HasAlternative(ctx))
	if len(p.marked) <= p.fail {
		return nil, errors.New("HTTP 429: rate limit")
	}
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok")}, nil
}

// Only a call another model would take over is told so: the last of the
// chain, and a session without one, wait a rate limit out.
func TestCallsAreMarkedWhileAnotherModelIsLeft(t *testing.T) {
	for _, c := range []struct {
		chain []string
		fail  int
		want  []bool
	}{
		{nil, 0, []bool{false}},
		{[]string{"b", "c"}, 2, []bool{true, true, false}},
	} {
		p := &ctxProvider{fail: c.fail}
		a, _ := newAgent(t, &fake{}, nil)
		a.UpdateSettings(func(s *Settings) { s.Provider = p })
		a.Fallbacks = c.chain
		if _, err := a.call(context.Background(), func(Event) {}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(p.marked, c.want) {
			t.Errorf("chain %v: marked %v, want %v", c.chain, p.marked, c.want)
		}
	}
}
