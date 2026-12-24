package agent

import "sync/atomic"

// callWatch holds the function told of each tool call, shared by an
// agent and its subagents so that setting it once covers them all.
type callWatch struct {
	f atomic.Pointer[func(input []byte) (done func())]
}

func (a *Agent) callsRef() *callWatch {
	if w := a.calls.Load(); w != nil {
		return w
	}
	a.calls.CompareAndSwap(nil, &callWatch{})
	return a.calls.Load()
}

// WatchCalls sets what is told of every tool call's input before it
// runs; the function it returns is called when the call is over. Nil
// stops it. The watch for AI comments uses it to know what was written
// by the agent and not by the user (internal/aiwatch).
func (a *Agent) WatchCalls(f func(input []byte) (done func())) {
	if f == nil {
		a.callsRef().f.Store(nil)
		return
	}
	a.callsRef().f.Store(&f)
}

func (a *Agent) watchCall(input []byte) (done func()) {
	if w := a.calls.Load(); w != nil {
		if f := w.f.Load(); f != nil {
			return (*f)(input)
		}
	}
	return func() {}
}
