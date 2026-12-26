package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
)

// hookInput is the part of every hook's stdin the agent knows about any
// event: where, which session, under which mode.
func (a *Agent) hookInput(event string) hook.Input {
	in := hook.Input{Event: event, Mode: a.Settings().ModeName()}
	if h := a.HookRunner(); h != nil {
		in.Cwd = h.Cwd
	}
	in.SessionID, in.TranscriptPath = a.SessionRef()
	return in
}

// SessionRef is the session's id and the path of its transcript, or two
// empty strings for a session that is not written down.
func (a *Agent) SessionRef() (id, path string) {
	p, ok := a.Log.(interface{ Path() string })
	if !ok || p.Path() == "" {
		return "", ""
	}
	return strings.TrimSuffix(filepath.Base(p.Path()), ".jsonl"), p.Path()
}

// ModeName names the session's permission mode the way hooks and the
// status line command read it.
func (s Settings) ModeName() string {
	switch {
	case s.ReadOnly:
		return "read_only"
	case s.PlanMode:
		return "plan"
	case s.AutoApprove:
		return "yolo"
	case s.AutoMode:
		return "auto"
	case s.AutoEdits:
		return "auto_edits"
	}
	return "ask"
}

// runHook runs an event's hooks and shows the user what they said to the
// user (systemMessage, "message"). It returns the combined result; with
// no hook bound it runs nothing and returns an empty one.
func (a *Agent) runHook(ctx context.Context, in hook.Input, emit func(Event)) hook.Result {
	h := a.HookRunner()
	if !h.Has(in.Event) {
		return hook.Result{Input: in.Input}
	}
	if a.dryHookSkipped(in.Event) {
		return hook.Result{Input: in.Input}
	}
	res := h.Run(ctx, in)
	// Notes, a denial's reason and a stop hook's continue text are read
	// by the model, and a hook that cats a config or a log can print a
	// key into them: they get the redaction tool output gets. The
	// rewritten Input is left alone, since it is what the tool runs and
	// may legitimately carry a secret.
	if !a.Off["scrub"] {
		for i, n := range res.Notes {
			res.Notes[i], _ = secret.Redact(n)
		}
		res.Reason, _ = secret.Redact(res.Reason)
		res.Continue, _ = secret.Redact(res.Continue)
	}
	if emit != nil {
		for _, m := range res.Messages {
			emit(Event{Kind: EvNotice, Text: in.Event + " hook: " + m})
		}
	}
	return res
}

// observeTimeout bounds an observing hook that runs after its moment has
// passed (a notification, a failed turn): nothing waits on it, but it
// must not outlive the session by much either.
const observeTimeout = 30 * time.Second

// fireHook runs an event's hooks in the background, for events whose
// hooks only observe: nothing they print changes what happens.
func (a *Agent) fireHook(in hook.Input) {
	h := a.HookRunner()
	if !h.Has(in.Event) || a.dryHookSkipped(in.Event) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), observeTimeout)
		defer cancel()
		h.Run(ctx, in)
	}()
}

// failureType classifies the error a turn ended on for stop_failure
// hooks, in the vocabulary other harnesses use for the same event.
func failureType(err error) string {
	switch {
	case errors.Is(err, ErrStuck):
		return "loop_detected"
	case errors.Is(err, ErrMaxIterations):
		return "max_turns"
	case llm.Truncated(err):
		return "server_error"
	}
	var se llm.StatusError
	status := 0
	if errors.As(err, &se) {
		status = se.HTTPStatus()
	}
	l := strings.ToLower(llm.ClassifyText(err))
	switch {
	case status == 401 || strings.Contains(l, "unauthorized") || strings.Contains(l, "invalid api key"):
		return "authentication_failed"
	case status == 402 || status == 403 || strings.Contains(l, "billing") || strings.Contains(l, "quota") || strings.Contains(l, "insufficient"):
		return "billing_error"
	case status == 429 || strings.Contains(l, "rate limit"):
		return "rate_limit"
	case status == 400 || status == 404 || status == 422:
		return "invalid_request"
	case status >= 500:
		return "server_error"
	}
	return "unknown"
}

// sessionHooks is where the session_start and session_end hooks stand
// for the conversation the agent holds.
type sessionHooks struct {
	mu sync.Mutex
	// started is set once session_start has fired for this session: it
	// fires as the session's first turn begins, which every front-end
	// reaches the same way.
	started bool
	// source is how the next session_start reports this session began,
	// set when OpenSession switches to it; "" means startup or resume,
	// read from whether it came with history.
	source string
	// lastCtx is the last hook-context block injected into the history;
	// see shouldInject.
	lastCtx string
}

// startSessionHook fires session_start before the first turn of a
// session, and returns what its hooks want the model to know.
func (a *Agent) startSessionHook(ctx context.Context, emit func(Event)) []string {
	a.sessHooks.mu.Lock()
	if a.sessHooks.started {
		a.sessHooks.mu.Unlock()
		return nil
	}
	a.sessHooks.started = true
	source := a.sessHooks.source
	a.sessHooks.mu.Unlock()
	if source == "" {
		source = "startup"
		if len(a.Messages) > 0 {
			source = "resume"
		}
	}
	in := a.hookInput(hook.SessionStart)
	in.Source = source
	return a.runHook(ctx, in, emit).Notes
}

// EndSession fires session_end for a session that ran a turn, and waits
// for its hooks: the process may exit right after. reason is exit, clear
// or resume.
func (a *Agent) EndSession(reason string) {
	a.sessHooks.mu.Lock()
	started := a.sessHooks.started
	a.sessHooks.started = false
	a.sessHooks.mu.Unlock()
	if !started {
		return
	}
	in := a.hookInput(hook.SessionEnd)
	in.Reason = reason
	ctx, cancel := context.WithTimeout(context.Background(), observeTimeout)
	defer cancel()
	a.runHook(ctx, in, nil)
}

// switchSessionHooks ends the session being left and says how the next
// one began.
func (a *Agent) switchSessionHooks(history []llm.Message) {
	next := "clear"
	if len(history) > 0 {
		next = "resume"
	}
	a.EndSession(next)
	a.sessHooks.mu.Lock()
	a.sessHooks.source = next
	a.sessHooks.mu.Unlock()
}

// shouldInject decides whether a hook-context block rides with this
// prompt. The very same block as the last one injected is skipped while
// a user message in the live history still carries it (inHistory), so a
// deterministic hook does not pay for the same bytes every turn. A
// changed block, or one a compaction, rewind, clear or resume dropped
// from the history, is injected again.
func (s *sessionHooks) shouldInject(text string, inHistory bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastCtx == text && inHistory {
		return false
	}
	s.lastCtx = text
	return true
}

// historyHasUserText reports whether a user message in the live
// history carries text in one of its text blocks.
func (a *Agent) historyHasUserText(text string) bool {
	a.msgMu.Lock()
	defer a.msgMu.Unlock()
	for i := len(a.Messages) - 1; i >= 0; i-- {
		if a.Messages[i].Role != llm.RoleUser {
			continue
		}
		for _, b := range a.Messages[i].Blocks {
			if b.Type == llm.BlockText && strings.Contains(b.Text, text) {
				return true
			}
		}
	}
	return false
}

// ErrPromptBlocked is returned by a turn whose prompt a user_prompt hook
// refused; nothing was sent or recorded.
type ErrPromptBlocked struct{ Reason string }

func (e *ErrPromptBlocked) Error() string { return "blocked by a user_prompt hook: " + e.Reason }

// promptHooks runs session_start (on a session's first turn) and
// user_prompt before a turn opens. A refusal ends the turn before
// anything is recorded; what the hooks want the model to know rides with
// the prompt as a text block marked as theirs.
func (a *Agent) promptHooks(ctx context.Context, blocks []llm.Block, emit func(Event)) ([]llm.Block, error) {
	notes := a.startSessionHook(ctx, emit)
	if a.HookRunner().Has(hook.UserPrompt) {
		in := a.hookInput(hook.UserPrompt)
		in.Prompt = firstText(blocks)
		res := a.runHook(ctx, in, emit)
		if res.Denied {
			return nil, &ErrPromptBlocked{Reason: res.Reason}
		}
		notes = append(notes, res.Notes...)
	}
	if len(notes) == 0 {
		return blocks, nil
	}
	text := "<hook-context>\n" + strings.Join(notes, "\n") + "\n</hook-context>"
	if !a.sessHooks.shouldInject(text, a.historyHasUserText(text)) {
		return blocks, nil
	}
	ctxBlock := llm.Block{Type: llm.BlockText, Text: text}
	return append(append([]llm.Block{}, blocks...), ctxBlock), nil
}

// guardSteering puts steering notes to the user_prompt hooks when one of
// them blocks on failure: a note is text on its way to the model as much
// as the prompt that opened the turn, and a guard that could be passed by
// typing during the turn would not be closed. A refused note is dropped and
// said to be. Without such a hook notes are delivered unasked, as before.
func (a *Agent) guardSteering(ctx context.Context, notes []string, emit func(Event)) []string {
	if len(notes) == 0 || !a.HookRunner().FailClosed(hook.UserPrompt) {
		return notes
	}
	kept := notes[:0]
	for _, n := range notes {
		in := a.hookInput(hook.UserPrompt)
		in.Prompt = n
		if res := a.runHook(ctx, in, emit); res.Denied {
			emit(Event{Kind: EvNotice, Text: "steering note not sent: " + (&ErrPromptBlocked{Reason: res.Reason}).Error()})
			continue
		}
		kept = append(kept, n)
	}
	return kept
}

// permissionHook runs permission_request hooks as a call is about to be
// put to the user, so a hook can answer in their place. A deny refuses
// the call. An allow (never a project hook's, see hook.Runner) skips the
// prompt, except for a call that must be asked whatever else allows it:
// a protected path, or a rewrite the user has not seen.
func (a *Agent) permissionHook(ctx context.Context, u *llm.Block, call *ToolCall, mustAsk bool, emit func(Event)) (allowed bool, refusal string) {
	if !a.HookRunner().Has(hook.PermissionAsk) {
		return false, ""
	}
	in := a.hookInput(hook.PermissionAsk)
	in.Tool, in.Input = u.Name, u.Input
	res := a.runHook(ctx, in, emit)
	switch {
	case res.Denied:
		return false, "Blocked by a permission_request hook: " + res.Reason
	case res.Allowed && !mustAsk:
		call.Warning = strings.TrimPrefix(call.Warning+"; allowed by a permission_request hook", "; ")
		return true, ""
	}
	return false, ""
}

// notifyHook tells notification hooks the session is waiting on the
// user: kind is permission_prompt or idle_prompt.
func (a *Agent) notifyHook(kind, msg string) {
	if !a.HookRunner().Has(hook.Notification) {
		return
	}
	in := a.hookInput(hook.Notification)
	in.Kind, in.Message = kind, msg
	if a.NotifyLink != nil {
		in.URL = a.NotifyLink(kind == "permission_prompt")
	}
	a.fireHook(in)
}

// subagentKind names a subagent for subagent hooks: its profile, or what
// kind of task started it.
func subagentKind(kid *subagent, profile *agentprofile.Profile) string {
	switch {
	case profile != nil:
		return profile.Name
	case kid.fork:
		return "fork"
	case kid.wt != nil:
		return "editor"
	}
	return "general"
}

// subagentStartHook runs subagent_start hooks as a subagent starts, and
// returns what they want the subagent told, ready to go after its brief.
func (a *Agent) subagentStartHook(ctx context.Context, id, kind string) string {
	if !a.HookRunner().Has(hook.SubagentStart) {
		return ""
	}
	in := a.hookInput(hook.SubagentStart)
	in.AgentID, in.Agent = id, kind
	notes := a.runHook(ctx, in, nil).Notes
	if len(notes) == 0 {
		return ""
	}
	return "\n\n<hook-context>\n" + strings.Join(notes, "\n") + "\n</hook-context>"
}

// subagentStopHook tells subagent_stop hooks a subagent finished, with
// the last thing it said.
func (a *Agent) subagentStopHook(id, kind string, child *Agent) {
	if !a.HookRunner().Has(hook.SubagentStop) {
		return
	}
	in := a.hookInput(hook.SubagentStop)
	in.AgentID, in.Agent, in.Text = id, kind, lastAssistantText(child.Messages)
	a.fireHook(in)
}

// turnEndHooks tells hooks how a turn ended: stop_failure when it failed
// (a turn the user cancelled did not fail), and an idle_prompt
// notification when it finished and the session waits on the user.
func (a *Agent) turnEndHooks(ctx context.Context, err error) {
	switch {
	case err == nil:
		a.notifyHook("idle_prompt", "janetcode is waiting for your input")
	case ctx.Err() == nil && a.HookRunner().Has(hook.StopFailure):
		in := a.hookInput(hook.StopFailure)
		in.ErrorType, in.Error = failureType(err), err.Error()
		a.fireHook(in)
	}
}
