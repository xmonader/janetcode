package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// /retry runs a turn that failed or was cancelled again, as ContinueFailed
// does: the model is sent the history as it stands, so the prompt is not
// added a second time and a call that already answered is not run again.
// Unlike the resume after a usage limit, which knows the turn it is waiting on just failed,
// a person can ask at any time, so the session log has to show that the
// last turn ended that way and the conversation still ends with it.

var (
	errRetryNothing = errors.New("nothing to retry: the last turn did not fail and was not cancelled")
	errRetryReplied = errors.New("cannot retry: the model's reply had already arrived when the turn stopped · send a message to carry on")
	errRetryChanged = errors.New("cannot retry: the conversation has changed since that turn · send a message to carry on")
	errRetryDied    = errors.New("the session died in that turn: /recover carries it on")
)

// Retryable is nil when Retry can carry on the last turn, and otherwise
// says why not.
func (a *Agent) Retryable() error {
	if a.Interrupted() != nil {
		return errRetryDied
	}
	events := a.logEvents()
	end := len(events) - 1
	for end >= 0 && events[end].Type != session.TypeTurnEnd {
		end--
	}
	if end < 0 {
		return errRetryNothing
	}
	if r := events[end].Reason; r != "cancelled" && !strings.HasPrefix(r, "error") {
		return errRetryNothing
	}
	// What the harness wrote on its own since (the note an /undo leaves)
	// is not the failed turn's to answer.
	for _, e := range events[end+1:] {
		if e.Surface && e.Type == session.TypeUserMessage && e.Message != nil && harnessOnly(*e.Message) {
			return errRetryChanged
		}
	}
	msgs := a.MessagesSnapshot()
	if len(msgs) == 0 || msgs[len(msgs)-1].Role != llm.RoleUser {
		return errRetryReplied
	}
	// Something joined a cancelled prompt, and with it the note telling
	// the model to leave that prompt alone.
	for _, b := range msgs[len(msgs)-1].Blocks {
		if b.Synthetic && b.Text == droppedPromptNote {
			return errRetryChanged
		}
	}
	return nil
}

// harnessOnly reports whether a user message holds no tool result and
// nothing a person wrote.
func harnessOnly(m llm.Message) bool {
	for _, b := range m.Blocks {
		if !b.Synthetic {
			return false
		}
	}
	return true
}

// Retry carries on the last turn, which failed or was cancelled.
func (a *Agent) Retry(ctx context.Context, emit func(Event)) error {
	if err := a.Retryable(); err != nil {
		return err
	}
	// The cancelled prompt is being asked after all: the next message
	// must not tell the model it was dropped.
	a.dropped = 0
	return a.ContinueFailed(ctx, emit)
}
