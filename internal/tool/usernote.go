package tool

import "context"

type userNoteKey struct{}

// WithUserNote gives the calls run under ctx a channel that is closed
// while a note the user sent the turn is waiting to be read. A call that
// only watches something ends early on it, so the model reads the note
// now and not when the watched thing is over. A call that does work
// ignores it.
func WithUserNote(ctx context.Context, noted <-chan struct{}) context.Context {
	return context.WithValue(ctx, userNoteKey{}, noted)
}

// userNote is that channel, nil (never ready) when there is none.
func userNote(ctx context.Context) <-chan struct{} {
	noted, _ := ctx.Value(userNoteKey{}).(<-chan struct{})
	return noted
}
