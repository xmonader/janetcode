package agent

import (
	"context"
	"sync"
	"time"
)

// Pausing holds a running turn without ending it: the model call and the
// tools already running finish, and the loop waits before its next model
// call until it is told to go on. Nothing is added to the conversation and
// the request after the wait is the one that would have been sent, so the
// provider's cached prefix is unaffected (though it can expire on its own,
// which the status says). Subagents, being part of a running tool, carry on.

// PauseState is where a running turn stands with a pause.
type PauseState int

const (
	// PauseNone is a turn that is not paused.
	PauseNone PauseState = iota
	// PausePending was asked for and takes effect before the next model call.
	PausePending
	// Paused is a turn waiting to be resumed.
	Paused
)

// pauser is guarded by mu: a front-end asks from its own goroutine.
type pauser struct {
	mu     sync.Mutex
	active bool // RunBlocks is running
	state  PauseState
	resume chan struct{}
	total  time.Duration // past waits, over the agent's life
	since  time.Time     // when the current wait began
}

// Pausable reports whether a turn is running that a pause would hold.
func (a *Agent) Pausable() bool {
	a.pause.mu.Lock()
	defer a.pause.mu.Unlock()
	return a.pause.active
}

// PauseState is the running turn's pause.
func (a *Agent) PauseState() PauseState {
	a.pause.mu.Lock()
	defer a.pause.mu.Unlock()
	return a.pause.state
}

// TogglePause asks the running turn to hold before its next model call,
// takes that back, or lets a held turn go on, and returns where it then
// stands. ok is false, and nothing changes, when no turn is running.
func (a *Agent) TogglePause() (state PauseState, ok bool) {
	p := &a.pause
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active {
		return PauseNone, false
	}
	switch p.state {
	case PauseNone:
		p.state = PausePending
	case PausePending:
		p.state = PauseNone
	case Paused:
		p.state = PauseNone
		close(p.resume)
	}
	return p.state, true
}

// PausedTotal is how long this agent's turns have spent paused, the wait
// going on now included. A front-end reads it when a turn starts and takes
// the difference off the turn's elapsed time.
func (a *Agent) PausedTotal() time.Duration {
	p := &a.pause
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.total
	if !p.since.IsZero() {
		d += time.Since(p.since)
	}
	return d
}

// PauseStatus is the status line's words for a pause, or "" when there is
// none.
func (a *Agent) PauseStatus() string {
	switch a.PauseState() {
	case PausePending:
		return "pausing after this step · /pause cancels"
	case Paused:
		s := "paused · /pause resumes"
		// Said only of an endpoint that was seen to cache at all.
		a.usageMu.Lock()
		reports := a.clock.reports
		a.usageMu.Unlock()
		if _, cold := a.cacheCold(time.Now()); cold && reports {
			s += " · prompt cache likely expired"
		}
		return s
	}
	return ""
}

func (a *Agent) pauseBegin() {
	p := &a.pause
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active, p.state = true, PauseNone
}

// pauseEnd closes the turn to pausing. A pause still pending had no model
// call left to hold, which is said unless the turn ended some other way.
func (a *Agent) pauseEnd(emit func(Event), err error) {
	p := &a.pause
	p.mu.Lock()
	lapsed := p.state == PausePending
	p.active, p.state = false, PauseNone
	p.mu.Unlock()
	if lapsed && err == nil {
		emit(Event{Kind: EvNotice, Text: "the turn ended before it could pause"})
	}
}

// holdIfPaused waits here while the turn is paused. The machine may sleep
// meanwhile (awake releases and retakes the hold), and the wait does not
// count towards the turn's running time. It returns ctx's error when the
// turn is cancelled while held.
func (a *Agent) holdIfPaused(ctx context.Context, emit func(Event), awake *func()) error {
	p := &a.pause
	p.mu.Lock()
	if p.state != PausePending {
		p.mu.Unlock()
		return nil
	}
	resume := make(chan struct{})
	p.state, p.resume, p.since = Paused, resume, time.Now()
	p.mu.Unlock()

	(*awake)()
	*awake = func() {}
	emit(Event{Kind: EvPhase, Text: "paused"})
	select {
	case <-resume:
	case <-ctx.Done():
	}

	p.mu.Lock()
	d := time.Since(p.since)
	p.total, p.since = p.total+d, time.Time{}
	if ctx.Err() != nil {
		p.state = PauseNone
	}
	p.mu.Unlock()
	a.turnStart = a.turnStart.Add(d)
	if err := ctx.Err(); err != nil {
		return err
	}
	*awake = a.keepAwakeStart()
	emit(Event{Kind: EvPhase, Text: "thinking"})
	return nil
}
