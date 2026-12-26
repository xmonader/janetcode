package agent

import (
	"context"

	"github.com/xmonader/janetcode/internal/llm"
)

// A turn that ended on an error (a plan limit, say) left its prompt or its
// tool results in the history with no reply after them. ContinueFailed
// sends the model that history again, as /recover does for a turn the
// session died in (durable.go): no new user message, and no call that
// already answered is run again.

// CanContinueFailed reports whether the history ends in something the
// model never replied to.
func (a *Agent) CanContinueFailed() bool {
	msgs := a.MessagesSnapshot()
	return len(msgs) > 0 && msgs[len(msgs)-1].Role == llm.RoleUser
}

// ContinueFailed carries on the last turn, which ended on an error.
func (a *Agent) ContinueFailed(ctx context.Context, emit func(Event)) error {
	if !a.CanContinueFailed() {
		return ErrNothingToContinue
	}
	// ended: that turn has its turn/end already.
	a.resume = &resumeState{turn: a.turnN, ended: true}
	return a.RunBlocks(ctx, nil, emit)
}
