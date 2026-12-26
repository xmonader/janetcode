package agent

// AwakeKeeper holds machine idle-sleep prevention until the returned
// release function is called (internal/awake.Keeper satisfies it).
type AwakeKeeper interface {
	Acquire() (release func())
}

func (a *Agent) keepAwakeStart() func() {
	if !a.KeepAwake || a.Awake == nil {
		return func() {}
	}
	return a.Awake.Acquire()
}
