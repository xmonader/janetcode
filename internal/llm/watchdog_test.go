package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWatchdogIdleFires(t *testing.T) {
	ctx, wd := Watch(context.Background(), StreamLimits{Idle: 40 * time.Millisecond, Max: -1})
	defer wd.Stop()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("idle timeout never fired")
	}
	err := wd.Wrap(ctx.Err())
	if !errors.Is(err, ErrStreamWatchdog) {
		t.Fatalf("err = %v, want a watchdog error", err)
	}
	var st *StreamStalled
	if !errors.As(err, &st) || st.Lifetime {
		t.Fatalf("want an idle stall, got %#v", err)
	}
	if !strings.Contains(err.Error(), "stream_idle_timeout") {
		t.Fatalf("error should name the setting: %v", err)
	}
}

func TestWatchdogTickHoldsIdleOff(t *testing.T) {
	ctx, wd := Watch(context.Background(), StreamLimits{Idle: 80 * time.Millisecond, Max: -1})
	defer wd.Stop()
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		wd.Tick()
		time.Sleep(10 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatalf("a stream that keeps producing was cut off: %v", wd.Err())
	}
}

func TestWatchdogLifetimeCapIsNotReset(t *testing.T) {
	ctx, wd := Watch(context.Background(), StreamLimits{Idle: -1, Max: 60 * time.Millisecond})
	defer wd.Stop()
	go func() {
		for i := 0; i < 100; i++ {
			wd.Tick()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("lifetime cap never fired")
	}
	var st *StreamStalled
	if err := wd.Wrap(ctx.Err()); !errors.As(err, &st) || !st.Lifetime {
		t.Fatalf("want a lifetime stall, got %v", err)
	}
}

func TestWatchdogWrapKeepsRealErrors(t *testing.T) {
	_, wd := Watch(context.Background(), StreamLimits{Idle: time.Hour, Max: time.Hour})
	defer wd.Stop()
	real := errors.New("http 500")
	if got := wd.Wrap(real); got != real {
		t.Fatalf("Wrap(%v) = %v, want it unchanged", real, got)
	}
	if wd.Wrap(nil) != nil {
		t.Fatal("Wrap(nil) must stay nil")
	}
}

func TestStreamLimitsResolve(t *testing.T) {
	got := StreamLimits{}.Resolve()
	if got.Idle != DefaultStreamIdle || got.Max != DefaultStreamMax {
		t.Fatalf("zero limits = %+v, want the defaults", got)
	}
	if off := (StreamLimits{Idle: -1, Max: -1}).Resolve(); off.Idle != 0 || off.Max != 0 {
		t.Fatalf("negative limits = %+v, want disabled", off)
	}
}

func TestNilWatchdogIsUsable(t *testing.T) {
	var wd *Watchdog
	wd.Tick()
	wd.Stop()
	if wd.Err() != nil {
		t.Fatal("a nil watchdog has no error")
	}
}

func TestWithStreamIdleOnlyTightens(t *testing.T) {
	// fires reports whether the watchdog cancelled within the time,
	// after a first byte when tick is set.
	fires := func(ctx context.Context, lim StreamLimits, within time.Duration, tick bool) bool {
		c, wd := Watch(ctx, lim)
		defer wd.Stop()
		if tick {
			wd.Tick()
		}
		select {
		case <-c.Done():
			return true
		case <-time.After(within):
			return false
		}
	}
	base := context.Background()
	if !fires(WithStreamIdle(base, 30*time.Millisecond), StreamLimits{Idle: time.Hour, Max: -1}, 2*time.Second, true) {
		t.Fatal("a shorter idle cap did not shorten the configured bound")
	}
	if !fires(WithStreamIdle(base, time.Hour), StreamLimits{Idle: 40 * time.Millisecond, Max: -1}, 2*time.Second, true) {
		t.Fatal("a longer cap must leave the configured bound alone")
	}
	if fires(WithStreamIdle(base, 20*time.Millisecond), StreamLimits{Idle: -1, Max: -1}, 150*time.Millisecond, true) {
		t.Fatal("a disabled idle bound must stay disabled")
	}
}

// Before its first byte a call is held to the provider's bound, not the
// subagent's shorter one: a model that thinks silently first is working.
// After the first byte the shorter bound applies.
func TestWithStreamIdleWaitsForFirstByte(t *testing.T) {
	ctx := WithStreamIdle(context.Background(), 30*time.Millisecond)
	lim := StreamLimits{Idle: 400 * time.Millisecond, Max: -1}

	c, wd := Watch(ctx, lim)
	start := time.Now()
	select {
	case <-c.Done():
		if d := time.Since(start); d < 300*time.Millisecond {
			t.Fatalf("cut after %v with no first byte, the main bound is 400ms", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("main bound never fired before the first byte")
	}
	wd.Stop()

	c, wd = Watch(ctx, lim)
	defer wd.Stop()
	wd.Tick()
	start = time.Now()
	select {
	case <-c.Done():
		if d := time.Since(start); d > 300*time.Millisecond {
			t.Fatalf("cut after %v once streaming, the cap is 30ms", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the shorter bound never applied after the first byte")
	}
}
