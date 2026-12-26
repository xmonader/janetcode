package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetryCarriesOnTheFailedTurn(t *testing.T) {
	r := newLimitRig(t, "openai", nil, "tool", "limit", "done")
	r.ask("write it")
	if v := r.view(); !strings.Contains(v, retryHint) {
		t.Fatalf("the error does not name /retry:\n%s", v)
	}
	written := filepath.Join(r.root, "a.txt")
	if err := os.WriteFile(written, []byte("edited since"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.keys("/retry")
	r.enter()
	r.pump(func() bool { return !r.m.turn.running && strings.Contains(r.view(), "all finished") })
	reqs := r.srv.requests()
	if len(reqs) != 3 || reqs[2] != reqs[1] {
		t.Fatalf("the refused request was not sent again as it was: %d requests", len(reqs))
	}
	if got, _ := os.ReadFile(written); string(got) != "edited since" {
		t.Fatalf("the finished call ran again: %q", got)
	}
	if r.m.limit.wait.Pending() {
		t.Fatal("still waiting for the limit after retrying")
	}
	r.keys("/retry")
	r.enter()
	if v := r.view(); !strings.Contains(v, "nothing to retry") || len(r.srv.requests()) != 3 {
		t.Fatalf("a finished turn was retried:\n%s", v)
	}
}
