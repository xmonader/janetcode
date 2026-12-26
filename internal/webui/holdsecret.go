package webui

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/secret"
)

// secretsDecided is where a message the page sends is held when it holds a
// credential. Nothing is done with such a message until it arrives with the
// user's choice: the answer is 428, naming the kinds found and no value,
// and the page asks and sends it again. The server keeps nothing meanwhile.
//
// line is what to act on. safe is what may be written down, the page's
// input history included. shell says text will run as a command.
func (s *server) secretsDecided(w http.ResponseWriter, text string, choice agent.SecretChoice, attach, shell bool) (line, safe string, ok bool) {
	ag := s.opts.Agent
	if ag == nil {
		return text, text, true
	}
	found := agent.FindSecrets(s.cwd(), text, attach && !shell)
	if len(found) == 0 {
		return text, ag.PromptSecrets.Written(text), true
	}
	switch choice {
	case agent.SecretByReference, agent.SecretRedacted, agent.SecretAsIs:
	case "":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPreconditionRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "not sent: the message looks like it holds " + secret.Kinds(found),
			"held":  secret.Kinds(found),
			"shell": shell,
		})
		return "", "", false
	default:
		http.Error(w, `secrets must be "reference", "redact" or "send"`, http.StatusBadRequest)
		return "", "", false
	}
	if vars := ag.PromptSecrets.Decide(found, choice); len(vars) > 0 {
		s.notice("saved for this session as $" + strings.Join(vars, ", $"))
	}
	safe = ag.PromptSecrets.Apply(text)
	if shell {
		// A command runs as typed; only what is shared of it changes.
		return text, safe, true
	}
	return safe, safe, true
}
