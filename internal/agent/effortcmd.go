package agent

import (
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/cmdresult"
	"github.com/xmonader/janetcode/internal/llm"
)

// EffortCommand is /effort in every front-end: alone it reports the tier
// the session is asking for and whether the provider behind it does
// anything with one; a tier name sets it; up and down step the ladder.
//
// It changes the session only. The tier rides on every request from the
// next one onward (see Agent.Effort), so nothing has to be rebuilt and
// nothing is written to the config file — /config effort=… is the
// spelling that persists.
func (a *Agent) EffortCommand(arg string) (cmdresult.Result, error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	cur := a.Settings()
	switch arg {
	case "":
		return cmdresult.Result{Sheet: a.effortSheet(cur), SheetTitle: "effort", Plain: true}, nil
	case "up", "down", "+", "-":
		delta := 1
		if arg == "down" || arg == "-" {
			delta = -1
		}
		next, moved := llm.StepEffort(cur.Effort, delta)
		if !moved {
			return cmdresult.Result{Notes: []string{"effort is already at " + effortName(cur.Effort)}}, nil
		}
		return a.setEffort(next), nil
	case "default", "off", "auto":
		// The rung below "low": no tier is asked for at all.
		return a.setEffort(""), nil
	}
	if !llm.ValidEffort(arg) {
		return cmdresult.Result{Error: fmt.Sprintf("unknown effort %q · the tiers are %s (or default for the provider's own)", arg, llm.EffortList())}, nil
	}
	return a.setEffort(arg), nil
}

// setEffort writes the tier onto the live settings and says what it did.
func (a *Agent) setEffort(tier string) cmdresult.Result {
	a.UpdateSettings(func(s *Settings) { s.Effort = tier })
	note := "effort " + effortName(tier) + " · from the next model call"
	res := cmdresult.Result{Notes: []string{note}}
	switch sent, note := a.effortHonoured(); {
	case !sent:
		res.Tips = []string{effortUnsent(note)}
	case note != "":
		res.Tips = []string{note}
	}
	return res
}

// effortName spells a tier for a person, including the empty one.
func effortName(tier string) string {
	if tier == "" {
		return "default (the provider's own)"
	}
	return tier
}

// effortHonoured reports whether the session's provider asks for a tier
// on the session's model, and what it says about that model.
func (a *Agent) effortHonoured() (bool, string) {
	s := a.Settings()
	if s.Provider == nil {
		return false, ""
	}
	if me, ok := s.Provider.(llm.ModelEffortAware); ok {
		return me.EffortSupport(s.Model)
	}
	return llm.HonoursEffort(s.Provider, s.Model), ""
}

// effortUnsent says why a tier is remembered and not sent.
func effortUnsent(note string) string {
	if note == "" {
		note = "this provider does not take a reasoning tier"
	}
	return note + ", so the setting is remembered but not sent; tiers apply to Anthropic, native Gemini, OpenAI Responses and OpenRouter providers, and to DeepSeek, Kimi K3 and GLM 5.2+ on their own hosts"
}

func (a *Agent) effortSheet(cur Settings) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "effort: %s\n", effortName(cur.Effort))
	sb.WriteString("tiers:  ")
	for i, e := range llm.EffortTiers {
		if i > 0 {
			sb.WriteString("  ")
		}
		if e == cur.Effort {
			sb.WriteString("[" + e + "]")
		} else {
			sb.WriteString(e)
		}
	}
	sb.WriteString("\n")
	sent, note := a.effortHonoured()
	switch {
	case cur.Provider == nil:
		sb.WriteString("no provider yet: the tier will apply to whichever one you connect to, if it takes one\n")
	case sent && note != "":
		fmt.Fprintf(&sb, "%s asks for the tier on every call · %s\n", cur.Provider.Name(), note)
	case sent:
		fmt.Fprintf(&sb, "%s asks for the tier on every call; a model that will not take this one is served the tier below it instead\n", cur.Provider.Name())
	default:
		fmt.Fprintf(&sb, "%s: %s\n", cur.Provider.Name(), effortUnsent(note))
	}
	sb.WriteString("/effort <tier> changes this session · /effort up and /effort down step the ladder · /config effort=<tier> also writes it to the config file")
	return sb.String()
}

// effortFloorTier is what the calls after a runaway-reasoning cut ask for.
const effortFloorTier = "low"

// callEffort is the tier the next call on prov asks for: the session's,
// except after a runaway-reasoning cut.
func (a *Agent) callEffort(prov llm.Provider, model string) string {
	// The calls after a cut, to the end of the turn (startTurn clears
	// it), ask for the floor even where the provider keys its cache on
	// the tier: the session's tier just produced a loop on this history,
	// and a second loop ends the turn, which costs more than one prompt
	// billed uncached.
	if a.thinkLowNext && prov != nil && llm.HonoursEffort(prov, model) {
		return effortFloorTier
	}
	return a.Settings().Effort
}
