package webui

import (
	"strings"
	"testing"
)

func TestWebRetryCarriesOnTheFailedTurn(t *testing.T) {
	w := newWebLimit(t, "openai")
	waitFor(t, w.idle)
	if !w.s.statusNow().Retryable {
		t.Fatal("the failed turn is not offered for retry")
	}
	if err := w.s.runCommand("/retry"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return w.idle() && strings.Contains(w.thread(), "all finished") })
	reqs := w.requests()
	if len(reqs) != 2 || reqs[1] != reqs[0] {
		t.Fatalf("not the refused request again: %q", reqs)
	}
	if w.waiting() {
		t.Fatal("still waiting for the limit")
	}
	if w.s.statusNow().Retryable {
		t.Fatal("a finished turn is offered for retry")
	}
	if err := w.s.runCommand("/retry"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.thread(), "nothing to retry") || len(w.requests()) != 2 {
		t.Fatalf("a finished turn was retried:\n%s", w.thread())
	}
}
