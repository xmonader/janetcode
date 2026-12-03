package agent

import (
	"compress/flate"
	"errors"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// A reasoning loop is a reply whose thinking goes round in circles inside
// one streaming call: the same paragraphs, reshuffled or with a counter
// bumped, for tens of thousands of characters. The loop detector
// (loop.go) sees repeated tool calls and repeated messages, but a model
// stuck in its own thinking produces neither until it stops, and it may
// not stop before the output limit: glm-5.3 on zai streamed 12k reasoning
// tokens in 41 s on the step the user cancelled with "it was looping".
//
// The measure is how well the recent reasoning compresses. Repetition is
// what a compressor removes, so a window that shrinks to a few percent of
// its size is text the model has already written. On real sessions the
// gap is wide: the last 16 KiB of every reasoning block over 8k
// characters in the session store (21 blocks, up to 65k characters, the
// longest a genuine but verbose design pass) compressed to 0.37–0.50 of
// its size with deflate at its fastest level, a dense markdown results
// table to 0.20, and synthetic loops (one paragraph repeated, repeated
// with a counter, its sentences shuffled each time) to 0.04–0.06.
// thinkRepeatRatio sits between the two with room on both sides.
const (
	// thinkRepeatFloor is how much reasoning a call must have streamed
	// before its repetition is measured at all: a short reply has not
	// had room to loop, and a small window measures noise.
	thinkRepeatFloor = 12_000
	// thinkRepeatWindow is how much of the most recent reasoning is
	// measured. A loop with a longer period than this is left to the
	// ceiling.
	thinkRepeatWindow = 16 << 10
	// thinkRepeatEvery is how much new reasoning arrives between two
	// measurements, so the cost is one 16 KiB compression per 2 KiB
	// streamed rather than one per delta.
	thinkRepeatEvery = 2 << 10
	// thinkRepeatRatio is the compressed-to-raw size at or under which
	// the window counts as repeating itself.
	thinkRepeatRatio = 0.12
	// defaultReasoningCeiling is the most reasoning one call may stream
	// when Agent.ReasoningCeiling is zero. It is a backstop for a loop
	// the window cannot see, so it sits well above the longest genuine
	// block seen (65k characters) with room for high-effort runs.
	defaultReasoningCeiling = 250_000
)

// errThinkRepeat and errThinkCeiling are the causes a call is cancelled
// with when its reasoning ran away.
var (
	errThinkRepeat  = errors.New("the model's reasoning kept repeating itself")
	errThinkCeiling = errors.New("the model's reasoning ran past the ceiling")
)

// ErrReasoningLoop ends a turn whose replies ran away in their reasoning
// twice. It is an ErrStuck, so whatever handles a stuck turn handles it,
// but it prints only its own text: wrapping ErrStuck put "stuck repeating
// the same tool call" in front of it, which a headless run showed as the
// reason although no tool call had repeated.
var ErrReasoningLoop error = reasoningLoopError{}

type reasoningLoopError struct{}

func (reasoningLoopError) Error() string { return "the model's reasoning kept repeating itself" }

// Is makes the error an ErrStuck for errors.Is.
func (reasoningLoopError) Is(target error) bool { return target == ErrStuck }

// reasoningLoopNote is what the model is told before the retry. The
// runaway reasoning is not in the history, so the note is all it learns.
const reasoningLoopNote = "[harness] Your last reply was stopped because your reasoning started repeating itself and was discarded. Think briefly this time: take the next concrete step with a tool call, or answer concisely."

// thinkWatch watches one call's reasoning for a loop or the ceiling. It
// keeps only the recent window, not the whole reasoning.
type thinkWatch struct {
	repeat  bool // measure repetition; off leaves only the ceiling
	ceiling int  // characters; zero or less is no ceiling
	chars   int
	since   int
	window  []byte
	zw      *flate.Writer
	counter byteCounter
	// ratio is the last measurement, for the debug log.
	ratio float64
}

// byteCounter is an io.Writer that only counts.
type byteCounter int

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

// newThinkWatch returns the watch for the next call, or nil when both the
// repetition check and the ceiling are off.
func (a *Agent) newThinkWatch() *thinkWatch {
	ceiling := a.ReasoningCeiling
	if ceiling == 0 {
		ceiling = defaultReasoningCeiling
	}
	w := &thinkWatch{repeat: !a.Off["thinkloop"], ceiling: ceiling}
	if !w.repeat && w.ceiling <= 0 {
		return nil
	}
	return w
}

// note takes one stream event and returns the cause to cancel the call
// with, or nil to let it run.
func (w *thinkWatch) note(e llm.Event) error {
	if w == nil || e.Type != llm.EventThinkingDelta || e.Text == "" {
		return nil
	}
	w.chars += len(e.Text)
	if w.ceiling > 0 && w.chars > w.ceiling {
		return errThinkCeiling
	}
	if !w.repeat {
		return nil
	}
	w.window = append(w.window, e.Text...)
	if len(w.window) > 2*thinkRepeatWindow {
		// Trim in halves rather than per delta: copying 16 KiB every
		// few bytes would be the hot path's whole cost.
		w.window = append(w.window[:0], w.window[len(w.window)-thinkRepeatWindow:]...)
	}
	w.since += len(e.Text)
	if w.chars < thinkRepeatFloor || w.since < thinkRepeatEvery {
		return nil
	}
	w.since = 0
	if w.measure() <= thinkRepeatRatio {
		return errThinkRepeat
	}
	return nil
}

// measure compresses the window and returns its compressed-to-raw ratio.
func (w *thinkWatch) measure() float64 {
	win := w.window
	if len(win) > thinkRepeatWindow {
		win = win[len(win)-thinkRepeatWindow:]
	}
	w.counter = 0
	if w.zw == nil {
		// BestSpeed cannot fail as a level.
		w.zw, _ = flate.NewWriter(&w.counter, flate.BestSpeed)
	} else {
		w.zw.Reset(&w.counter)
	}
	_, _ = w.zw.Write(win)
	_ = w.zw.Close()
	w.ratio = float64(w.counter) / float64(len(win))
	return w.ratio
}

// thinkRunaway reports whether a call was ended by its reasoning running
// away rather than by the user or the provider.
func thinkRunaway(cause error) bool {
	return errors.Is(cause, errThinkRepeat) || errors.Is(cause, errThinkCeiling)
}

// reasoningRunaway answers a call cut for runaway reasoning. The first in
// a turn takes the half-streamed reply off the screen and sends the model
// back with a note, asking the next call for the lowest tier; a second
// ends the turn, since the same history has now produced a runaway twice.
// It reports whether the turn goes on, or else the error it ends on.
func (a *Agent) reasoningRunaway(cause error, g *turnGates, emit func(Event)) (retry bool, stop error) {
	emit(Event{Kind: EvDiscard})
	what := "kept repeating itself"
	if errors.Is(cause, errThinkCeiling) {
		what = "ran past the reasoning ceiling"
	}
	if g.reasoningLoops == 0 {
		g.reasoningLoops++
		a.thinkLowNext = true
		a.noteEffort(effortOverthink)
		emit(Event{Kind: EvNotice, Text: "the model's reasoning " + what + "; stopped that reply and asked for a concise one"})
		a.appendHarnessText(reasoningLoopNote)
		return true, nil
	}
	reason := "the model's reasoning " + what + " twice"
	a.loopMu.Lock()
	a.loops.reason = reason
	a.loopMu.Unlock()
	emit(Event{Kind: EvNotice, Text: "turn stopped: " + reason})
	a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: a.turnN, Reason: "stuck"})
	return false, ErrReasoningLoop
}
