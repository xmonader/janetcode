package team

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// act is what one member does in one turn.
type act func(ctx context.Context, t Turn) (Reply, error)

// say answers with text.
func say(text string) act {
	return func(context.Context, Turn) (Reply, error) { return Reply{Text: text}, nil }
}

func boom(context.Context, Turn) (Reply, error) { return Reply{}, errors.New("boom") }

// fake runs members from scripts. It asks the engine's gate as a real one
// does, before each act.
type fake struct {
	t      *testing.T
	e      *Engine
	mu     sync.Mutex
	script map[string][]act
	inputs map[string][]string
	order  []string
	notes  []string
	gives  []string // delivered to working members
	work   bool
	spent  float64
	events chan string
}

func (f *fake) Run(ctx context.Context, t Turn) (Reply, error) {
	if err := f.e.Gate(ctx, t.Member); err != nil {
		return Reply{}, err
	}
	f.mu.Lock()
	f.inputs[t.Member] = append(f.inputs[t.Member], t.Input)
	f.order = append(f.order, t.Member)
	var a act
	if s := f.script[t.Member]; len(s) > 0 {
		a, f.script[t.Member] = s[0], s[1:]
	}
	f.mu.Unlock()
	if a == nil {
		a = say("report of " + t.Member)
	}
	return a(ctx, t)
}

func (f *fake) Deliver(member, note string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gives = append(f.gives, member+": "+note)
}

func (f *fake) HasWork(string) bool { return f.work }

func (f *fake) Spent() (float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spent, true
}

func (f *fake) ran() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.order, " ")
}

func (f *fake) input(member string, turn int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if turn >= len(f.inputs[member]) {
		f.t.Fatalf("%s had %d turns, want turn %d", member, len(f.inputs[member]), turn)
	}
	return f.inputs[member][turn]
}

// until waits for the engine to say something holding want.
func (f *fake) until(want string) string {
	for ev := range f.events {
		if strings.Contains(ev, want) {
			return ev
		}
	}
	return ""
}

func newFake(t *testing.T, file string, script map[string][]act, set func(*Options)) (*Engine, *fake) {
	t.Helper()
	spec, err := Parse("crew", file)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{t: t, script: script, inputs: map[string][]string{}, events: make(chan string, 1000)}
	opt := Options{Runner: f, CanWait: true, Notify: func(s string) { f.events <- s }}
	if set != nil {
		set(&opt)
	}
	f.e = New(spec, "fix the bug", opt)
	return f.e, f
}

// start runs the team on its own goroutine.
func start(e *Engine) <-chan Status {
	done := make(chan Status, 1)
	go func() { done <- e.Run(context.Background()) }()
	return done
}

// hold is an act that says it has started and waits to be let go.
func hold(started chan<- string, release <-chan struct{}, then act) act {
	return func(ctx context.Context, t Turn) (Reply, error) {
		started <- t.Member
		select {
		case <-release:
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		}
		return then(ctx, t)
	}
}

func handOff(to, message, status string) act {
	return func(_ context.Context, t Turn) (Reply, error) {
		if _, err := t.Calls.HandOff(to, message, status); err != nil {
			return Reply{}, err
		}
		return Reply{Text: "done"}, nil
	}
}

func memberOf(s Status, name string) MemberStatus {
	i := slices.IndexFunc(s.Members, func(m MemberStatus) bool { return m.Name == name })
	return s.Members[i]
}

func want(t *testing.T, got, sub string) {
	t.Helper()
	if !strings.Contains(got, sub) {
		t.Errorf("%q does not hold %q", got, sub)
	}
}
