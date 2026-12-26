package limitresume

import (
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/quota"
)

var mark = Mark{Session: "s", Provider: "p", Model: "m", Messages: 3}

type clockAt struct{ t time.Time }

func (c *clockAt) waiter() *Waiter {
	return &Waiter{Now: func() time.Time { return c.t }, Jitter: func() time.Duration { return 10 * time.Second }}
}

func limit(at time.Time) llm.UsageLimit { return llm.UsageLimit{Window: "5-hour", Resets: at} }

func TestWaiterFiresOnceAfterTheResetAndItsDelay(t *testing.T) {
	c := &clockAt{time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)}
	w := c.waiter()
	note := w.Arm(limit(c.t.Add(4*time.Hour)), mark, "esc")
	for _, want := range []string{"5-hour usage limit reached for p", "resets at 16:00", "in 4h 0m", "esc cancels"} {
		if !strings.Contains(note, want) {
			t.Errorf("notice %q lacks %q", note, want)
		}
	}
	c.t = c.t.Add(4*time.Hour + 5*time.Second)
	if v := w.Check(mark, true); v != Waiting {
		t.Fatalf("fired before the delay: %v", v)
	}
	// The machine slept: far past the time is still due, once.
	c.t = c.t.Add(9 * time.Hour)
	if v := w.Check(mark, false); v != Waiting {
		t.Fatalf("fired while busy: %v", v)
	}
	if v := w.Check(mark, true); v != Due {
		t.Fatalf("not due: %v", v)
	}
	if v := w.Check(mark, true); v != Waiting || w.Pending() {
		t.Fatalf("fired twice: %v", v)
	}
}

func TestWaiterNeverFiresInASessionThatWasLeft(t *testing.T) {
	for name, m := range map[string]Mark{
		"session":  {Session: "t", Provider: "p", Model: "m", Messages: 3},
		"provider": {Session: "s", Provider: "q", Model: "m", Messages: 3},
		"model":    {Session: "s", Provider: "p", Model: "n", Messages: 3},
		"history":  {Session: "s", Provider: "p", Model: "m", Messages: 2},
	} {
		c := &clockAt{time.Now()}
		w := c.waiter()
		w.Arm(limit(c.t.Add(time.Hour)), mark, "esc")
		c.t = c.t.Add(2 * time.Hour)
		if v := w.Check(m, true); v != Left || w.Pending() {
			t.Errorf("%s changed: %v", name, v)
		}
	}
}

func TestWaiterStopsRepeating(t *testing.T) {
	c := &clockAt{time.Now()}
	w := c.waiter()
	resume := func(reset time.Time) {
		t.Helper()
		w.Arm(limit(reset), mark, "esc")
		if !w.Pending() {
			t.Fatal("not waiting")
		}
		c.t = reset.Add(time.Minute)
		if v := w.Check(mark, true); v != Due {
			t.Fatalf("not due: %v", v)
		}
	}
	first := c.t.Add(time.Hour)
	resume(first)
	// The same reset again (already past) says nothing.
	if n := w.Arm(limit(first), mark, "esc"); n != "" || w.Pending() {
		t.Fatalf("waits again on a past reset: %q", n)
	}
	resume(c.t.Add(time.Hour))
	// Not later than the one before: stop.
	early := c.t.Add(30 * time.Minute)
	w.last = early.Add(time.Hour)
	if n := w.Arm(limit(early), mark, "esc"); !strings.Contains(n, "not continued again") || w.Pending() {
		t.Fatalf("an earlier reset: %q", n)
	}
	for range MaxResumes {
		resume(c.t.Add(time.Hour))
	}
	if n := w.Arm(limit(c.t.Add(time.Hour)), mark, "esc"); !strings.Contains(n, "already continued 3 times") || w.Pending() {
		t.Fatalf("a fourth continuation: %q", n)
	}
}

func TestWaiterOnlyTellsALongWindow(t *testing.T) {
	c := &clockAt{time.Now()}
	w := c.waiter()
	n := w.Arm(limit(c.t.Add(50*time.Hour)), mark, "esc")
	if w.Pending() || !strings.Contains(n, "too far off") || !strings.Contains(n, "in 2d 2h") {
		t.Fatalf("%q, pending %v", n, w.Pending())
	}
}

func TestFromQuotaTakesTheLastExhaustedWindow(t *testing.T) {
	now := time.Now()
	full := func(name, short string, in time.Duration) quota.Window {
		w := quota.Window{Name: name, Short: short, Used: 100}
		if in != 0 {
			w.Resets = now.Add(in)
		}
		return w
	}
	l, ok := FromQuota(quota.Report{Windows: []quota.Window{full("5-hour", "5h", time.Hour), full("weekly", "wk", 9*time.Hour), full("x web tools", "web", 99*time.Hour), {Name: "monthly", Used: 40, Resets: now.Add(500 * time.Hour)}}}, now)
	if !ok || l.Window != "weekly" || !l.Resets.Equal(now.Add(9*time.Hour)) {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := FromQuota(quota.Report{Windows: []quota.Window{full("5-hour", "5h", time.Hour), full("weekly", "wk", 0)}}, now); ok {
		t.Fatal("an exhausted window with no reset time must not be guessed")
	}
	if _, ok := FromQuota(quota.Report{Windows: []quota.Window{{Name: "5-hour", Used: 90, Resets: now.Add(time.Hour)}}}, now); ok {
		t.Fatal("nothing is used up")
	}
}
