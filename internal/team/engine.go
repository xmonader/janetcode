package team

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// State is where a team stands.
type State string

const (
	Running  State = "running"
	Paused   State = "paused"
	Stopped  State = "stopped"
	Finished State = "finished"
	Failed   State = "failed"
)

// Over reports a state nothing leads out of.
func (s State) Over() bool { return s == Stopped || s == Finished || s == Failed }

// MemberState is where one member stands.
type MemberState string

const (
	Waiting      MemberState = "waiting"
	Working      MemberState = "working"
	MemberPaused MemberState = "paused"
	Done         MemberState = "done"
	MemberFailed MemberState = "failed"
	Dismissed    MemberState = "dismissed"
)

// TurnKind says what a member is run for.
type TurnKind int

const (
	// Work is a member's ordinary turn.
	Work TurnKind = iota
	// Answer is one turn to answer a teammate's question. It must not edit:
	// others may be reading the shared tree.
	Answer
	// Coordinate is the coordinator deciding what happens next.
	Coordinate
)

// Turn is one run of one member.
type Turn struct {
	Member string
	Input  string
	Kind   TurnKind
	// Calls are what the member's team tools do during this turn.
	Calls Calls
}

// Reply is what a turn ended with.
type Reply struct {
	Text string
	// Limit, when set, says which limit of the member cut the turn short;
	// Text is then what it had by then.
	Limit string
}

// Runner runs the members. Every method but Run must return at once.
type Runner interface {
	// Run runs one turn and returns when it ends. A member keeps its
	// conversation between turns. Before each model call it must ask
	// Engine.Gate. An error that another try cannot mend is a *Fatal.
	Run(ctx context.Context, t Turn) (Reply, error)
	// Deliver hands a note to a member that is in a turn, to read before
	// its next model call.
	Deliver(member, note string)
	// HasWork reports changes the member's team has made that are not yet
	// in the project.
	HasWork(member string) bool
	// Spent is what the team has cost so far; known is false when none of
	// it has a price.
	Spent() (usd float64, known bool)
}

// Fatal is a failure that ends the team: a spending limit, say.
type Fatal struct{ Err error }

func (f *Fatal) Error() string { return f.Err.Error() }
func (f *Fatal) Unwrap() error { return f.Err }

var (
	errOver = errors.New("the team has ended")
)

// ErrOver is returned for a command to a team that has ended.
var ErrOver = errOver

// Options are what an Engine needs from its caller.
type Options struct {
	Runner Runner
	// Notify is told each thing that happens, in a sentence. It is called
	// with no lock held.
	Notify func(string)
	// Clean prepares a member's words for another to read: redaction and a
	// cap on their length.
	Clean func(string) string
	// CanWait says somebody is there to answer a paused team. Without it a
	// member that fails twice fails the team instead of pausing it.
	CanWait bool
	// After and Now are the clock, replaced in tests. After calls f once d
	// has passed and returns what stops that.
	After func(d time.Duration, f func()) (stop func() bool)
	Now   func() time.Time
}

// note is something waiting for a member's next turn.
type note struct{ from, text string }

type member struct {
	spec  *Member
	state MemberState
	inbox []note
	// turns counts the turns started; busy is set while one runs.
	turns int
	busy  bool
	// retry is set by Retry, or by Resume, for a member that failed.
	retry  bool
	failed string
	sent   int
	asks   int
	cancel context.CancelFunc
	report string
	limit  string
}

// Engine runs one team on one task.
type Engine struct {
	spec Spec
	task string
	opt  Options

	mu      sync.Mutex
	changed chan struct{} // closed and replaced on every change of state
	state   State
	outcome string
	members map[string]*member // by lower-case name
	rounds  int
	// byUser is a pause somebody asked for, which answering a member's
	// failure does not lift.
	byUser bool
	cancel context.CancelFunc
	// The time limit: what is left of it, and the running timer.
	left      time.Duration
	since     time.Time
	stopTimer func() bool
	report    string
	// held are the messages a flow was still sending back at its limit.
	held []string
}

// New makes a team ready to Run. spec must have been validated.
func New(spec Spec, task string, opt Options) *Engine {
	if opt.Notify == nil {
		opt.Notify = func(string) {}
	}
	if opt.Clean == nil {
		opt.Clean = func(s string) string { return s }
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.After == nil {
		opt.After = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	e := &Engine{spec: spec, task: task, opt: opt, state: Running, changed: make(chan struct{}), members: map[string]*member{}}
	for i := range e.spec.Members {
		m := &e.spec.Members[i]
		e.members[strings.ToLower(m.Name)] = &member{spec: m, state: Waiting}
	}
	return e
}

// Waits reports whether a paused team has somebody to answer it, which is
// to say it is not run in the foreground.
func (e *Engine) Waits() bool { return e.opt.CanWait }

// Spec is the team being run.
func (e *Engine) Spec() Spec { return e.spec }

func (e *Engine) member(name string) *member {
	return e.members[strings.ToLower(strings.TrimSpace(name))]
}

// wake tells whoever waits that something changed. e.mu is held.
func (e *Engine) wake() {
	close(e.changed)
	e.changed = make(chan struct{})
}

func (e *Engine) notify(format string, args ...any) { e.opt.Notify(fmt.Sprintf(format, args...)) }

// end puts the team in a final state, once, and cancels everything in it.
// e.mu is held.
func (e *Engine) endLocked(state State, outcome string) {
	if e.state.Over() {
		return
	}
	e.state, e.outcome = state, outcome
	e.stopClockLocked()
	if e.cancel != nil {
		e.cancel()
	}
	e.wake()
}

func (e *Engine) end(state State, outcome string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endLocked(state, outcome)
}

func (e *Engine) startClockLocked() {
	if e.spec.MaxMinutes == 0 || e.stopTimer != nil || e.state.Over() {
		return
	}
	e.since = e.opt.Now()
	e.stopTimer = e.opt.After(e.left, func() {
		e.end(Stopped, fmt.Sprintf("stopped at the time limit of %d minutes", e.spec.MaxMinutes))
	})
}

func (e *Engine) stopClockLocked() {
	if e.stopTimer == nil {
		return
	}
	e.stopTimer()
	e.stopTimer = nil
	e.left = max(e.left-e.opt.Now().Sub(e.since), 0)
}

// Gate is asked before each model call of a member. It waits while the
// team is paused and refuses once it has ended or spent its money.
func (e *Engine) Gate(ctx context.Context, name string) error {
	held := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.mu.Lock()
		m := e.member(name)
		switch {
		case e.state.Over():
			e.mu.Unlock()
			return errOver
		case e.state != Paused:
			if held && m != nil && m.state == MemberPaused {
				m.state = Working
			}
			e.mu.Unlock()
			return e.checkCost()
		}
		if m != nil && m.busy {
			held = true
			if m.state != MemberPaused {
				m.state = MemberPaused
				e.wake()
			}
		}
		ch := e.changed
		e.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}
}

func (e *Engine) checkCost() error {
	if e.spec.MaxCost <= 0 {
		return nil
	}
	spent, known := e.opt.Runner.Spent()
	if !known || spent < e.spec.MaxCost {
		return nil
	}
	why := fmt.Sprintf("stopped at the team's cost limit: spent $%.4f of $%.4f", spent, e.spec.MaxCost)
	e.end(Stopped, why)
	return &Fatal{errors.New(why)}
}

// Pause holds the team: members finish the model call they are in, and
// nothing new starts.
func (e *Engine) Pause() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Over() {
		return errOver
	}
	if e.state == Paused {
		return errors.New("the team is already paused")
	}
	e.byUser = true
	e.pauseLocked()
	return nil
}

func (e *Engine) pauseLocked() {
	e.state = Paused
	e.stopClockLocked()
	e.wake()
}

// Resume lets a paused team go on; members that had failed try again.
func (e *Engine) Resume() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Over() {
		return errOver
	}
	if e.state != Paused {
		return errors.New("the team is not paused")
	}
	for _, m := range e.members {
		if m.failed != "" {
			m.retry = true
		}
	}
	e.state, e.outcome, e.byUser = Running, "", false
	e.startClockLocked()
	e.wake()
	return nil
}

// Stop ends the team. What it has done is kept.
func (e *Engine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Over() {
		return errOver
	}
	e.endLocked(Stopped, "stopped")
	return nil
}

// The bounds on messages to a member.
const (
	maxMessageBytes = 16 * 1024
	maxMessages     = 32
)

// Message sends text to a member, or to the coordinator when name is "".
// A working member reads it before its next model call, another at its
// next turn. fromUser says whose words they are.
func (e *Engine) Message(name, text string, fromUser bool) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("the message is empty")
	}
	if len(text) > maxMessageBytes {
		return "", fmt.Errorf("the message is over %d KB", maxMessageBytes>>10)
	}
	if name == "" {
		if name = e.spec.Coordinator; name == "" {
			return "", errors.New("say which member the message is for: this team has no coordinator")
		}
	}
	from := "the parent agent"
	if fromUser {
		from = "the user"
	}
	e.mu.Lock()
	m := e.member(name)
	switch {
	case m == nil:
		e.mu.Unlock()
		return "", fmt.Errorf("no member is called %q (%s)", name, strings.Join(e.names(), ", "))
	case e.state.Over():
		e.mu.Unlock()
		return "", errOver
	case m.state == Dismissed:
		e.mu.Unlock()
		return "", fmt.Errorf("%s was dismissed", m.spec.Name)
	case m.sent >= maxMessages:
		e.mu.Unlock()
		return "", fmt.Errorf("%s has had %d messages already", m.spec.Name, maxMessages)
	}
	m.sent++
	if !m.busy {
		m.inbox = append(m.inbox, note{from: from, text: text})
		e.mu.Unlock()
		return m.spec.Name + " will read it at its next turn", nil
	}
	e.mu.Unlock()
	e.opt.Runner.Deliver(m.spec.Name, "Message from "+from+":\n"+text)
	return m.spec.Name + " will read it before its next model call", nil
}

// Dismiss removes a member. Its turn is cancelled and steps with nobody
// left are skipped. The only editor is kept while its work is not in the
// project, unless force is set.
func (e *Engine) Dismiss(name string, force bool) error {
	work := false
	if m, ok := e.spec.Member(name); ok && m.Edit && !force && len(e.spec.Editors()) == 1 {
		work = e.opt.Runner.HasWork(m.Name)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.member(name)
	switch {
	case m == nil:
		return fmt.Errorf("no member is called %q (%s)", name, strings.Join(e.names(), ", "))
	case e.state.Over():
		return errOver
	case m.state == Dismissed:
		return fmt.Errorf("%s was already dismissed", m.spec.Name)
	case m.spec.Name == e.spec.Coordinator:
		return fmt.Errorf("%s is the coordinator: without it nothing decides what happens next; stop the team instead", m.spec.Name)
	case work:
		return fmt.Errorf("%s is the only member who edits and its changes are not in the project; add force to dismiss it (the changes stay in the team's patch)", m.spec.Name)
	}
	m.state, m.failed, m.inbox = Dismissed, "", nil
	if m.cancel != nil {
		m.cancel()
	}
	e.resumeAfterFailureLocked()
	e.wake()
	return nil
}

// Retry has a member that failed try again.
func (e *Engine) Retry(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.member(name)
	switch {
	case m == nil:
		return fmt.Errorf("no member is called %q (%s)", name, strings.Join(e.names(), ", "))
	case e.state.Over():
		return errOver
	case m.failed == "":
		return fmt.Errorf("%s has not failed", m.spec.Name)
	}
	m.retry, m.failed = true, ""
	e.resumeAfterFailureLocked()
	e.wake()
	return nil
}

// resumeAfterFailureLocked lets a team paused by failures go on once none
// of them is waiting for an answer.
func (e *Engine) resumeAfterFailureLocked() {
	if e.state != Paused || e.byUser || e.outcome == "" {
		return
	}
	for _, m := range e.members {
		if m.failed != "" {
			return
		}
	}
	e.state, e.outcome = Running, ""
	e.startClockLocked()
}

func (e *Engine) names() []string {
	out := make([]string, len(e.spec.Members))
	for i, m := range e.spec.Members {
		out[i] = m.Name
	}
	return out
}

// MemberStatus is one member in a Status.
type MemberStatus struct {
	Name  string
	State MemberState
	// Turns is how many turns it has started.
	Turns int
	// Failed is why it is waiting for retry or dismiss.
	Failed string
	// Limit is the member's own limit that cut its last turn short.
	Limit  string
	Report string
}

// Status is a team at one moment, and, once it has ended, its result.
type Status struct {
	State State
	// Outcome is the sentence on why it ended, or why it paused by itself.
	Outcome string
	// Report is the coordinator's final report, or the reports of the last
	// step that ran.
	Report string
	Rounds int
	// Held is what was still being sent back at the round limit.
	Held []string
	// Unread names the members with messages they never got to.
	Unread  []string
	Members []MemberStatus
}

// Status is the team as it stands.
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := Status{State: e.state, Outcome: e.outcome, Report: e.report, Rounds: e.rounds, Held: e.held}
	for _, sm := range e.spec.Members {
		m := e.member(sm.Name)
		s.Members = append(s.Members, MemberStatus{Name: sm.Name, State: m.state, Turns: m.turns, Failed: m.failed, Limit: m.limit, Report: m.report})
		if e.state.Over() {
			for _, n := range m.inbox {
				if n.from == "the user" || n.from == "the parent agent" {
					s.Unread = append(s.Unread, sm.Name)
					break
				}
			}
		}
	}
	return s
}
