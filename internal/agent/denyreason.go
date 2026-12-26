package agent

import (
	"strings"

	"github.com/xmonader/janetcode/internal/secret"
)

// sharedReason is what the model is given of the reason a user typed when
// denying a call. It is the user's text, so what a message would be held
// for is taken out: the prompt that takes the reason has no card to ask on.
func (a *Agent) sharedReason(reason string, emit func(Event)) string {
	reason = a.PromptSecrets.Apply(reason)
	found := secret.Confident(reason)
	if len(found) == 0 {
		return reason
	}
	for _, f := range found {
		reason = strings.ReplaceAll(reason, f.Value, secret.Placeholder)
	}
	emit(Event{Kind: EvNotice, Text: "your reason held " + secret.Kinds(found) + ": the model was given " + secret.Placeholder + " in its place"})
	return reason
}
