package hook

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// A hook that is a guard -- a policy check before a command runs -- is
// worth nothing if breaking it opens the gate. "on_failure": "block" says
// so for that one hook: when it cannot answer, the action is refused and
// the refusal names the hook and why.

const (
	failIgnore = "ignore"
	failBlock  = "block"
)

// failClosedEvents are the events whose action can still be refused when
// the hook is asked. stop is not one: refusing to let a turn end would pay
// for more model calls over a script the model cannot repair.
var failClosedEvents = []string{PreTool, PermissionAsk, UserPrompt}

func (h Hook) blocks() bool { return h.OnFailure == failBlock }

func (h Hook) validateOnFailure(event string) error {
	switch h.OnFailure {
	case "", failIgnore:
		return nil
	case failBlock:
		for _, e := range failClosedEvents {
			if e == event {
				return nil
			}
		}
		return fmt.Errorf("on_failure: \"block\" is not possible on %s, which cannot block anything; only %s can", event, strings.Join(failClosedEvents, ", "))
	}
	return fmt.Errorf("on_failure is %q: want \"block\" or \"ignore\"", h.OnFailure)
}

// misspelledOnFailure refuses the spellings a JSON decoder would skip in
// silence, which would leave a guard open while its author believes it
// closed.
func misspelledOnFailure(raw json.RawMessage) error {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return nil
	}
	for k := range keys {
		norm := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(k))
		if norm == "onfailure" && !strings.EqualFold(k, "on_failure") {
			return fmt.Errorf("unknown key %q: did you mean \"on_failure\"?", k)
		}
	}
	return nil
}

// FailClosed reports whether a hook bound to the event blocks on failure.
func (r *Runner) FailClosed(event string) bool {
	if r == nil {
		return false
	}
	for _, h := range r.Config.For(event) {
		if h.blocks() {
			return true
		}
	}
	return false
}

// Guards is the runner's hooks for events, for an agent that works on the
// session's behalf: they may refuse, rewrite or ask, but an allow is not
// passed on, as the session's allow rules are not. They still run in the
// session's directory, so a script named by a relative path is the
// project's and not a copy the agent could have edited. Nil when there are
// none.
func (r *Runner) Guards(events ...string) *Runner {
	if r == nil {
		return nil
	}
	g := *r
	g.Config.Hooks, g.noAllow = Hooks{}, true
	for _, e := range events {
		if hs := r.Config.For(e); len(hs) > 0 {
			g.Config.Hooks[e] = hs
		}
	}
	if len(g.Config.Hooks) == 0 {
		return nil
	}
	return &g
}

// matches reports whether the hook is for this occurrence of its event.
func (h Hook) matches(in Input) (bool, error) {
	target := in.target()
	if matchAll(h.Match) || target == "" {
		return true, nil
	}
	re, err := matchRe(h.Match)
	if err != nil {
		return false, err
	}
	return re.MatchString(target) || matchesAlias(h.Match, in.Event, target), nil
}

// firstBlocking is the index of the first hook that blocks on failure and
// would have run for in, or -1.
func firstBlocking(hooks []Hook, in Input) int {
	for i, h := range hooks {
		if ok, err := h.matches(in); h.blocks() && (ok || err != nil) {
			return i
		}
	}
	return -1
}

// brokenAnswer says why what a blocking hook printed cannot be trusted as
// an answer, or "" when it can. Plain text stays a note; something that was
// meant as a decision and cannot be read as one is a failure.
func brokenAnswer(text string, o Output, parsed bool) string {
	if !parsed {
		for _, mark := range []string{`"decision"`, `"permissionDecision"`, `"continue"`} {
			if strings.Contains(text, mark) {
				return "its answer is not one JSON object"
			}
		}
		if strings.HasPrefix(text, "{") {
			return "its answer is not valid JSON"
		}
		return ""
	}
	switch o.Decision {
	case "", "allow", "approve", "ask", "deny", "block", "defer":
		return ""
	}
	return fmt.Sprintf("unknown decision %q", o.Decision)
}

// failReasonCap bounds the reason: it is shown to the user and, for a tool
// call, read by the model.
const failReasonCap = 500

// fail refuses the action for a blocking hook that could not answer.
func (r *Runner) fail(res Result, label, why string) Result {
	// Redacted before it is cut, so no part of a key survives the cut.
	why, _ = secret.Redact(strings.Join(strings.Fields(why), " "))
	label, _ = secret.Redact(label)
	res.Denied, res.Allowed = true, false
	res.Reason = label + " failed and is set to block on failure: " + textfmt.Clip(why, failReasonCap)
	r.logf("%s", res.Reason)
	return res
}
