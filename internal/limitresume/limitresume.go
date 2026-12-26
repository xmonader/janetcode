// Package limitresume holds the wait for a used-up plan window to reset,
// after which the interactive front ends carry the interrupted turn on.
// It decides; the terminal and the web page draw and run. Headless, ACP
// and the SDK do not use it: they fail as they did.
package limitresume

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/quota"
)

const (
	// MaxWait is the longest a session waits; a later reset is only told.
	MaxWait = 24 * time.Hour
	// MaxResumes bounds how often one turn is carried on.
	MaxResumes = 3
)

// Mark is the session a wait belongs to. A wait never fires in another.
type Mark struct {
	Session, Provider, Model string
	// Messages is the history's length: shorter means it was rewritten.
	Messages int
}

func (m Mark) left(now Mark) bool {
	return m.Session != now.Session || m.Provider != now.Provider || m.Model != now.Model || now.Messages < m.Messages
}

// Verdict is what Check found.
type Verdict int

const (
	Waiting Verdict = iota // nothing to do (yet)
	Due                    // carry the turn on now
	Left                   // the session changed: the wait is gone
)

// Waiter is one session's wait. It is not safe for concurrent use.
type Waiter struct {
	// Now and Jitter replace the clock and the random delay (tests).
	Now    func() time.Time
	Jitter func() time.Duration

	pending *wait
	// resumes and last count the continuations of the turn that keeps
	// hitting the limit, and the reset the latest one waited for.
	resumes int
	last    time.Time
}

type wait struct {
	limit llm.UsageLimit
	at    time.Time
	mark  Mark
}

// now is the wall clock, without the monotonic reading: that one stops
// while the machine sleeps.
func (w *Waiter) now() time.Time {
	if w.Now != nil {
		return w.Now().Round(0)
	}
	return time.Now().Round(0)
}

// Arm takes a limit a turn just ended on and returns what to tell the
// user, "" when no reset time is known. Pending says whether it waits.
// cancel names what calls the wait off.
func (w *Waiter) Arm(l llm.UsageLimit, m Mark, cancel string) string {
	w.pending = nil
	now := w.now()
	if !l.Resets.After(now) {
		w.Cancel()
		return ""
	}
	head := fmt.Sprintf("%s reached for %s · resets at %s (in %s)", l.Name(), m.Provider, clock(l.Resets, now), left(l.Resets.Sub(now)))
	switch {
	case w.resumes > 0 && !l.Resets.After(w.last):
		w.Cancel()
		return head + " · hit again with no later reset, so this turn is not continued again · send a message after the reset"
	case w.resumes >= MaxResumes:
		w.Cancel()
		return head + fmt.Sprintf(" · already continued %d times, so it stops here · send a message after the reset", MaxResumes)
	case l.Resets.Sub(now) > MaxWait:
		w.Cancel()
		return head + " · too far off to wait for · send a message after the reset"
	}
	jitter := w.Jitter
	if jitter == nil {
		jitter = func() time.Duration { return 5*time.Second + rand.N(25*time.Second) }
	}
	w.pending = &wait{limit: l, at: l.Resets.Add(jitter()), mark: m}
	return head + " · the turn continues then by itself · " + cancel + " cancels"
}

// Pending reports whether a continuation is waiting.
func (w *Waiter) Pending() bool { return w.pending != nil }

// Status is the countdown, "" when nothing waits.
func (w *Waiter) Status() string {
	if w.pending == nil {
		return ""
	}
	now := w.now()
	return fmt.Sprintf("%s · continues at %s, in %s", w.pending.limit.Name(), clock(w.pending.limit.Resets, now), left(w.pending.limit.Resets.Sub(now)))
}

// Check says what to do now. idle is whether a turn could start: a due
// wait is held until it can.
func (w *Waiter) Check(m Mark, idle bool) Verdict {
	p := w.pending
	switch {
	case p == nil:
		return Waiting
	case p.mark.left(m):
		w.Cancel()
		return Left
	case !idle || w.now().Before(p.at):
		return Waiting
	}
	w.pending = nil
	w.resumes++
	w.last = p.limit.Resets
	return Due
}

// Cancel drops the wait and forgets the continuations so far. It reports
// whether something was waiting.
func (w *Waiter) Cancel() bool {
	was := w.pending != nil
	w.pending, w.resumes, w.last = nil, 0, time.Time{}
	return was
}

// FromQuota is the limit a provider's quota report shows as used up, for a
// refusal that named no time. Every exhausted window must say when it
// empties; the latest of them is when the next call can go.
func FromQuota(r quota.Report, now time.Time) (llm.UsageLimit, bool) {
	var l llm.UsageLimit
	if r.Err != nil {
		return l, false
	}
	for _, w := range r.Windows {
		// "web" counts web tool calls, not the model's.
		if w.Used < 100 || w.Short == "web" {
			continue
		}
		if !w.Resets.After(now) {
			return llm.UsageLimit{}, false
		}
		if w.Resets.After(l.Resets) {
			l = llm.UsageLimit{Window: w.Name, Resets: w.Resets}
		}
	}
	return l, !l.Resets.IsZero()
}

// clock is t in local time, with the day when it is not today.
func clock(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	layout := "15:04 MST"
	if y, m, d := t.Date(); !sameDate(now, y, m, d) {
		layout = "Mon 2 Jan 15:04 MST"
	}
	return t.Format(layout)
}

func sameDate(t time.Time, y int, m time.Month, d int) bool {
	ty, tm, td := t.Date()
	return ty == y && tm == m && td == d
}

// left is a countdown, coarse enough not to flicker.
func left(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(0, int(d.Round(time.Second)/time.Second)))
	}
	// Up to the next whole minute: "in 0m" before the time is a lie.
	m := int((d + time.Minute - time.Second) / time.Minute)
	switch {
	case m >= 24*60:
		return fmt.Sprintf("%dd %dh", m/(24*60), m/60%24)
	case m >= 60:
		return fmt.Sprintf("%dh %dm", m/60, m%60)
	}
	return fmt.Sprintf("%dm", m)
}
