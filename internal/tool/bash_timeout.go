package tool

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// A foreground command that reaches its timeout used to be killed, so a
// slow build or test lost its work and was run again from the start. Where
// there is a jobs registry it becomes a background job instead, as the
// hold limit and ctrl+g make one. Nobody chose to keep such a job, so
// unlike those it is bounded: in number, in lifetime and in output, and a
// -p run does not wait for it (see Job.TimedOut).

var (
	// timedOutLifetime bounds how long a moved command runs on.
	timedOutLifetime = time.Hour
	// timedOutMaxOutput bounds what one may print: its log is a file that
	// nothing truncates, and a command printing without end used to be
	// stopped by the timeout.
	timedOutMaxOutput int64 = 64 << 20
)

// maxTimedOutJobs is how many moved commands may run at once. A model that
// reruns a hanging command must not pile up processes; the next one is
// killed as before.
const maxTimedOutJobs = 3

const timedOutPoll = time.Second

type keepKillKey struct{}

// WithTimeoutKill marks a context whose bash commands are killed at their
// timeout and never moved to the background: a command the harness runs for
// itself, or one whose caller cannot follow a job.
func WithTimeoutKill(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepKillKey{}, true)
}

// movable reports whether a command that has reached its timeout may become
// a job. asked is the timeout the call gave (0 for none): one shorter than
// the default is a bound the model wants kept. A command in the sandbox or
// on another host is killed, as is a server, which never ends and gets
// serverTimeoutHint's advice instead, and one that already printed more
// than the buffer keeps.
func (t Bash) movable(ctx context.Context, command string, out *swapBuffer, asked int, timeout, def time.Duration) bool {
	if t.Jobs == nil || t.KillOnTimeout || ctx.Value(keepKillKey{}) != nil || ctx.Err() != nil {
		return false
	}
	if asked > 0 && timeout < def {
		return false
	}
	if (t.WS != nil && !t.WS.Local()) || (t.Sandbox != nil && t.Sandbox.Enabled()) {
		return false
	}
	if written, _ := out.progress(); out.max > 0 && written > int64(out.max) {
		return false
	}
	return serverTimeoutHint(command, out.String(), true) == ""
}

// adoptTimedOut is AdoptWith for a command that reached its timeout.
func (j *Jobs) adoptTimedOut(command string, cmd *exec.Cmd, out *swapBuffer, wait <-chan error, stdin io.WriteCloser) (*Job, error) {
	j.timedOutMu.Lock()
	defer j.timedOutMu.Unlock()
	n := 0
	for _, job := range j.Running() {
		if job.TimedOut {
			n++
		}
	}
	if n >= maxTimedOutJobs {
		return nil, fmt.Errorf("%d commands moved at their timeout are still running", n)
	}
	job, err := j.AdoptWith(command, cmd, out, wait, stdin)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	job.TimedOut = true
	j.mu.Unlock()
	go j.bound(job, out, timedOutLifetime, timedOutMaxOutput)
	return job, nil
}

// bound kills a moved job that outlives lifetime or prints more than
// maxOutput. The limits are handed over, not read here: a test sets them
// while an earlier test's job may still be starting.
func (j *Jobs) bound(job *Job, out *swapBuffer, lifetime time.Duration, maxOutput int64) {
	end := time.NewTimer(lifetime)
	defer end.Stop()
	tick := time.NewTicker(timedOutPoll)
	defer tick.Stop()
	for {
		select {
		case <-job.done:
			return
		case <-end.C:
		case <-tick.C:
			if n, _ := out.progress(); n <= maxOutput {
				continue
			}
		}
		_ = j.Kill(job.ID)
		return
	}
}
