package team

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Calls are what a member's team tools do during one of its turns. Each
// returns what to tell the member, or why it was refused.
type Calls interface {
	// HandOff reports the turn's end: status "done" (the default), "back"
	// with a member to return the work to, or, under a coordinator,
	// "blocked".
	HandOff(to, message, status string) (string, error)
	// Ask runs one turn of an idle teammate and returns its answer.
	Ask(ctx context.Context, name, question string) (string, error)
	// Assign and Finish are the coordinator's.
	Assign(to, message string) (string, error)
	Finish(report string) (string, error)
}

// turn is one member's turn and what it said through its tools. Its
// fields are guarded by the engine's lock.
type turn struct {
	e    *Engine
	m    *member
	kind TurnKind
	over bool

	message string
	blocked bool
	backs   []back

	// The coordinator's.
	assigned []back // to is who, message is what
	finished bool
	final    string
	lastTurn bool // no rounds are left, so nothing can be assigned
	wanted   bool // an assign was refused for that
}

var errTurnOver = errors.New("that turn is over; the team tools work only during a team's turn")

func (t *turn) lock() (func(), error) {
	t.e.mu.Lock()
	switch {
	case t.over:
		t.e.mu.Unlock()
		return nil, errTurnOver
	case t.e.state.Over():
		t.e.mu.Unlock()
		return nil, errOver
	}
	return t.e.mu.Unlock, nil
}

// HandOff implements Calls.
func (t *turn) HandOff(to, message, status string) (string, error) {
	unlock, err := t.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	e, me := t.e, t.m.spec.Name
	message = strings.TrimSpace(message)
	switch {
	case t.kind == Answer:
		return "", errors.New("you are answering a question: just answer it")
	case me == e.spec.Coordinator:
		return "", errors.New("a coordinator ends with finish, not hand_off")
	case message == "":
		return "", errors.New("hand_off needs a message: it is your report")
	}
	switch status {
	case "", "done":
		t.message, t.blocked, t.backs = message, false, nil
		return "recorded; end your turn now", nil
	case "blocked":
		if e.spec.Coordinator == "" {
			return "", errors.New("status is done or back")
		}
		t.message, t.blocked, t.backs = message, true, nil
		return "recorded as blocked; end your turn now", nil
	case "back":
	default:
		return "", fmt.Errorf("unknown status %q", status)
	}
	if e.spec.Coordinator != "" {
		return "", errors.New("this team has a coordinator: report done or blocked and it decides what happens next")
	}
	allowed := t.m.spec.SendsBack
	i := slices.IndexFunc(allowed, func(n string) bool { return strings.EqualFold(n, strings.TrimSpace(to)) })
	if i < 0 {
		if len(allowed) == 0 {
			return "", errors.New("you cannot send work back to anyone; report with status done")
		}
		return "", fmt.Errorf("you may send work back only to %s", strings.Join(allowed, ", "))
	}
	to = allowed[i]
	if e.member(to).state == Dismissed {
		return "", fmt.Errorf("%s was dismissed", to)
	}
	// An earlier step than one this member is working in.
	if theirs, mine := e.spec.stagesOf(to), e.spec.stagesOf(me); len(theirs) == 0 || theirs[0] >= slices.Max(mine) {
		return "", fmt.Errorf("%s does not work before you in the flow", to)
	}
	t.message = message
	t.backs = append(slices.DeleteFunc(t.backs, func(b back) bool { return b.to == to }), back{from: me, to: to, message: message})
	return "the work goes back to " + to + "; end your turn now", nil
}

// Ask implements Calls.
func (t *turn) Ask(ctx context.Context, name, question string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("the question is empty")
	}
	unlock, err := t.lock()
	if err != nil {
		return "", err
	}
	e, me := t.e, t.m.spec.Name
	allowed := t.m.spec.CanAsk
	i := slices.IndexFunc(allowed, func(n string) bool { return strings.EqualFold(n, strings.TrimSpace(name)) })
	var other *member
	switch {
	case t.kind == Answer:
		err = errors.New("you cannot ask a question while answering one")
	case i < 0 && len(allowed) == 0:
		err = errors.New("you cannot ask any teammate")
	case i < 0:
		err = fmt.Errorf("you may ask only %s", strings.Join(allowed, ", "))
	case t.m.asks >= MaxAsks:
		err = fmt.Errorf("you have asked %d questions this turn, which is the limit", MaxAsks)
	default:
		other = e.member(allowed[i])
		switch {
		case other.state == Dismissed:
			err = fmt.Errorf("%s was dismissed", other.spec.Name)
		case other.busy || other.failed != "":
			err = fmt.Errorf("%s is busy; go on without it", other.spec.Name)
		case other.turns == 0:
			err = fmt.Errorf("%s has not started yet", other.spec.Name)
		}
	}
	if err != nil {
		unlock()
		return "", err
	}
	name = other.spec.Name
	t.m.asks++
	before := other.state
	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := e.startLocked(other, Answer, cancel)
	unlock()
	e.notify("%s asks %s", me, name)

	var reply Reply
	err = e.Gate(askCtx, name)
	if err == nil {
		reply, err = e.run(askCtx, Turn{Member: name, Kind: Answer, Calls: a,
			Input: e.frame(note{from: "teammate " + me + ", who asks you a question", text: e.opt.Clean(question)}) +
				"\n\nAnswer it in this one turn. You cannot change files or hand off while answering."})
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.finishLocked(other, a)
	if other.state != Dismissed {
		other.state = before
	}
	e.wake()
	switch {
	case other.state == Dismissed:
		return "", fmt.Errorf("%s was dismissed before it answered", name)
	case err != nil:
		return "", fmt.Errorf("%s could not answer: %s", name, e.opt.Clean(err.Error()))
	}
	return e.frame(note{from: "teammate " + name, text: e.opt.Clean(reply.Text)}), nil
}

// Assign implements Calls.
func (t *turn) Assign(to, message string) (string, error) {
	unlock, err := t.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	e := t.e
	message = strings.TrimSpace(message)
	m := e.member(to)
	switch {
	case t.kind != Coordinate:
		return "", errors.New("only the coordinator assigns work")
	case t.finished:
		return "", errors.New("you have already finished")
	case t.lastTurn:
		t.wanted = true
		return "", errors.New("the round limit is reached: nothing more can be assigned; call finish")
	case m == nil:
		return "", fmt.Errorf("no member is called %q; the team is %s", to, strings.Join(e.names(), ", "))
	case m == t.m:
		return "", errors.New("you cannot assign work to yourself")
	case m.state == Dismissed:
		return "", fmt.Errorf("%s was dismissed", m.spec.Name)
	case message == "":
		return "", errors.New("say what it should do")
	}
	name := m.spec.Name
	if i := slices.IndexFunc(t.assigned, func(b back) bool { return b.to == name }); i >= 0 {
		t.assigned[i].message += "\n\n" + message
		return "added to " + name + "'s assignment; " + notStarted, nil
	}
	for _, b := range t.assigned {
		other := e.member(b.to)
		if m.spec.Edit && other.spec.Edit {
			return "", fmt.Errorf("%s and %s both edit; only one editor may work at a time, so assign %s after %s has reported", other.spec.Name, name, name, other.spec.Name)
		}
		if m.spec.Edit || other.spec.Edit {
			return "", fmt.Errorf("an editor cannot work beside readers, who would read a moving tree; assign %s after %s has reported", name, other.spec.Name)
		}
	}
	t.assigned = append(t.assigned, back{from: t.m.spec.Name, to: name, message: message})
	return "assigned to " + name + "; " + notStarted, nil
}

// notStarted tells a coordinator why waiting for the work gets it nothing:
// a model that reads the files to see it done would go on for ever.
const notStarted = "nobody starts until your turn ends, so assign the rest and then answer in a line without calling tools"

// Finish implements Calls.
func (t *turn) Finish(report string) (string, error) {
	unlock, err := t.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	switch {
	case t.kind != Coordinate:
		return "", errors.New("only the coordinator finishes the team")
	case strings.TrimSpace(report) == "":
		return "", errors.New("finish needs the final report")
	case len(t.assigned) > 0:
		return "", errors.New("you have assigned work that has not run; end your turn and finish after its report")
	}
	t.finished, t.final = true, strings.TrimSpace(report)
	return "the team finishes when your turn ends", nil
}
