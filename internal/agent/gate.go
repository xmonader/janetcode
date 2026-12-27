package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/evidence"
	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/proof"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/verify"
)

// maxStopContinues bounds how often stop hooks may extend one turn.
const maxStopContinues = 3

// gateState tracks verification within one turn.
type gateState struct {
	rounds int
	seen   int  // a.mutations when the checks last ran
	final  bool // report a forced stop's checks without buying repair consults
	// preNoted is set once the turn has been reminded of failures that
	// were there before it (see baselineGate).
	preNoted bool
	// waited is set once the turn has waited for its forks, and beside names
	// those that were still writing when the wait ended.
	waited bool
	beside string
}

// verifyGate runs the project's verification commands when the model ends
// a turn after changing something. A failure is fed back and the turn
// continues; a pass is reported. Checks rerun only after further changes,
// and at most verify.MaxRounds failures are sent back.
func (a *Agent) verifyGate(ctx context.Context, g *gateState, emit func(Event)) bool {
	a.noteSubagentMerges() // a fork may have finished since the last step
	gate, _ := a.VerifyGate()
	if !gate.Enabled() || a.mutations == 0 || a.mutations == g.seen {
		return false
	}
	// While /accept tests are being written or await approval they are
	// meant to fail; a project check running them would send the model
	// back to "fix" the one state the phase is supposed to end in.
	if phase, on := a.acceptPhase(); on && (phase == session.AcceptWriting || phase == session.AcceptProposed) {
		return false
	}
	if !g.waited {
		g.waited = true
		if g.beside = a.awaitForks(ctx, emit); g.beside != "" {
			emit(Event{Kind: EvNotice, Text: g.beside + " still changing files after " + forkWait.String() + "; checking anyway, and again after the next change"})
		}
		if ctx.Err() != nil {
			return false
		}
	}
	g.seen = a.mutations
	emit(Event{Kind: EvNotice, Text: "verifying: " + strings.Join(gate.CommandNames(), " · ")})
	var res verify.Result
	feedback := ""
	if run := a.usableBaseline(); run != nil {
		// With a baseline, what this turn broke goes back on the usual
		// rounds; what was broken before goes back once, as a reminder.
		res, feedback = a.baselineGate(ctx, g, gate, run, emit)
		a.logGate(session.GateVerify, res)
		if ctx.Err() != nil {
			return false
		}
		a.working.Verify = res.Summary()
		if res.OK() {
			emit(Event{Kind: EvNotice, Text: res.Summary()})
			return false
		}
		if feedback == "" {
			return false
		}
		if g.preNoted && !strings.HasPrefix(feedback, verify.RegressionLead) {
			// The reminder is not a repair round: no round is spent, no
			// cascade or consult is bought for a failure the turn did not
			// cause.
			a.appendHarnessText(feedback)
			return true
		}
	} else {
		res = gate.Run(ctx)
		a.logGate(session.GateVerify, res)
		if ctx.Err() != nil {
			return false
		}
		a.working.Verify = res.Summary()
		if res.Mutation != nil && res.Mutation.Scored() {
			a.logEvent(res.Mutation.Event())
		}
		if res.OK() {
			emit(Event{Kind: EvNotice, Text: res.Summary()})
			return false
		}
		feedback = res.Feedback()
	}
	if g.final {
		emit(Event{Kind: EvNotice, Text: res.Summary(), IsError: true})
		return true
	}
	g.rounds++
	if g.rounds > verify.MaxRounds {
		emit(Event{Kind: EvNotice, Text: res.Summary() + " · giving up after " + fmt.Sprint(verify.MaxRounds) + " rounds"})
		return false
	}
	// The optional decision provider gets a say before the round is
	// spent: a confident environmental/flaky/unrelated verdict ends the
	// turn without spending a model call on it. The round is counted
	// either way, so the worst case of a wrong answer is one round
	// fewer, never a loop.
	if a.triageFailure(ctx, res, emit) {
		emit(Event{Kind: EvNotice, Text: res.Summary() + " · repair round not spent (" + fmt.Sprint(g.rounds) + "/" + fmt.Sprint(verify.MaxRounds) + ")"})
		return false
	}
	// The cascade, after triage has had its say: a repair round the
	// decision provider vetoed as environmental or flaky never reaches
	// here, so a missing dependency does not buy a strong-model round.
	// That veto is free -- it is the ordering, not a second call.
	if g.rounds >= a.EscalateRounds() {
		a.escalate(fmt.Sprintf("the verification gate failed %d round(s)", g.rounds), emit)
	}
	emit(Event{Kind: EvNotice, Text: fmt.Sprintf("%s · sending the model back to fix it (%d/%d)", res.Summary(), g.rounds, verify.MaxRounds)})
	// The second forced consult: the project's own checks have said the
	// work is wrong, which is the one trigger with a real signal behind
	// it. It goes in before the feedback so the model reads the failure
	// last, closest to its next call.
	a.adviseOnGateFailure(ctx, feedback, emit)
	// Which of the turn's hunks did it, worked out by the harness rather
	// than left for the model to guess (see localize.go). Only on a
	// repair round: a reminder of failures the turn did not cause
	// returned above.
	if res.Failed != "" {
		feedback += a.localizeFailure(ctx, res.Output, emit)
	}
	if g.beside != "" {
		feedback += "\n\nThe checks ran while " + g.beside + " was still changing files. If the failure is in its unfinished work, leave that work to it."
	}
	a.appendHarnessText(feedback)
	return true
}

// forkWait bounds how long the checks wait for forks that are changing files.
var forkWait = 2 * time.Minute

// awaitForks waits until no background fork is part way through changing the
// files the checks are about to read: a check of half finished work fails for
// no reason the model could repair. It returns the forks that were still at it
// when the time was up. The checks run beside those, since a run of one prompt
// has no later turn to leave them to; what they write afterwards counts as a
// change of the turn it falls in (see executeTool), and is checked then.
func (a *Agent) awaitForks(ctx context.Context, emit func(Event)) string {
	tt := a.TaskTool()
	names := tt.writingForks()
	if len(names) == 0 {
		return ""
	}
	emit(Event{Kind: EvNotice, Text: "the checks wait for " + strings.Join(names, ", ") + ", still changing files"})
	limit := time.NewTimer(forkWait)
	defer limit.Stop()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-limit.C:
			return strings.Join(names, ", ")
		case <-poll.C:
			if names = tt.writingForks(); len(names) == 0 {
				a.noteSubagentMerges()
				return ""
			}
		}
	}
}

// writingForks names the running children that share the parent's tree and
// have changed files in it during their current turn.
func (t *Task) writingForks() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for _, id := range t.order {
		if k := t.children[id]; k != nil && !k.done && k.wt == nil && k.agent != nil && k.agent.wroteShared.Load() {
			out = append(out, fmt.Sprintf("%q (%s)", k.desc, id))
		}
	}
	return out
}

// logGate records each command a gate ran as a session.TypeGate event,
// so the verdict fold (see FoldOutcomeIn) counts a gate's runs as checks
// the turn ran. Only a failure's output is kept on the event; every run
// also carries, in Extra (evidence.GateExtra), its exit code, a digest of
// what it printed, its evidence status and a one-line summary: what
// signed evidence records and `--proof verify` compares a re-run against.
// Commands the gate never reached (an earlier one failed, or the run was
// cancelled) are logged with status not_run, and an interrupted command
// with status cancelled: neither is a pass or a failure, and the verdict
// fold ignores them (evidence.GateSkipped).
func (a *Agent) logGate(source string, res verify.Result) {
	root := a.RootDir()
	runs := map[string]verify.Run{}
	for _, r := range res.Runs {
		runs[r.Name] = r
	}
	log := func(name string, failed bool) {
		r, ran := runs[name]
		ex := evidence.GateExtra{Exit: r.Exit}
		ev := session.Event{Type: session.TypeGate, Turn: a.turnN, Name: name, Source: source, DurationMs: r.Duration.Milliseconds()}
		switch {
		case !ran:
			ex.Exit, ex.Status = 0, string(evidence.NotRun)
		case r.Cancelled:
			ex.Status = string(evidence.Cancelled)
		default:
			ex.Status = string(evidence.Classify(r.Exit, r.Output, false))
			ex.Output, ex.OutputPartial = proof.OutputDigest(r.Output, root)
			ex.Summary = evidence.Summarize(r.Output)
			if failed {
				ev.Output, ev.IsError = r.Output, true
			}
		}
		if b, err := json.Marshal(ex); err == nil {
			ev.Extra = b
		}
		a.logEvent(ev)
	}
	for _, c := range res.Passed {
		log(c, false)
	}
	if res.Failed != "" {
		log(res.Failed, !runs[res.Failed].Cancelled)
	}
	for _, c := range res.NotRun {
		log(c, false)
	}
}

// stopHook gives stop hooks a chance to send the model back to work. It
// reports whether the turn continues.
func (a *Agent) stopHook(ctx context.Context, text string, stops *int, emit func(Event)) bool {
	hooks := a.HookRunner()
	if !hooks.Has(hook.Stop) || *stops >= maxStopContinues {
		return false
	}
	in := a.hookInput(hook.Stop)
	in.Text = text
	res := a.runHook(ctx, in, emit)
	if res.Continue == "" {
		return false
	}
	*stops++
	emit(Event{Kind: EvNotice, Text: fmt.Sprintf("stop hook sent the model back to work (%d/%d): %s", *stops, maxStopContinues, res.Continue)})
	a.appendHarnessText("[A stop hook did not accept this as done]\n" + res.Continue)
	return true
}
