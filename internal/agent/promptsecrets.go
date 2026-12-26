package agent

import (
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

// SecretChoice is what the user chose for a message that holds a
// credential.
type SecretChoice string

const (
	// SecretByReference keeps the value here: it becomes a session secret,
	// as one typed at a request_secret prompt does, and the model is given
	// the variable's name in its place.
	SecretByReference SecretChoice = "reference"
	// SecretRedacted sends [redacted] in its place.
	SecretRedacted SecretChoice = "redact"
	// SecretAsIs sends the message as it was typed.
	SecretAsIs SecretChoice = "send"
)

// FindSecrets reports the credentials a submitted message would send:
// those typed or pasted into text and, when its @mentions are to be
// expanded from cwd, those in the files it would attach.
func FindSecrets(cwd, text string, attach bool) []secret.Finding {
	if staysLocal(text) {
		return nil
	}
	if attach {
		text, _ = prompt.ExpandMentions(cwd, text)
	}
	return secret.Confident(text)
}

// staysLocal reports whether text is a line none of which is given to the
// model: a "!!command", or a command whose arguments may well hold a
// credential, as an MCP server's token goes into its config entry. Asking what the model may see of it would be
// beside the point, and a variable that lives for one session, saved in its
// place, would break the entry at the next start.
func staysLocal(text string) bool {
	text = strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(text, "!"); ok && strings.HasPrefix(strings.TrimSpace(rest), "!") {
		return true
	}
	name, _, _ := strings.Cut(text, " ")
	switch strings.ToLower(name) {
	case "/mcp", "/config", "/ssh":
		return true
	}
	return false
}

// PromptSecrets remembers the values the user chose not to send, so they
// are replaced wherever the message goes: what was typed, what its @mentions
// attach, a queued or steered copy, a command's output. The zero value is
// ready. In memory only.
type PromptSecrets struct {
	mu   sync.Mutex
	repl map[string]string // value -> what is sent instead
}

// Decide records the user's choice for found and returns the variables a
// SecretByReference choice exported.
func (p *PromptSecrets) Decide(found []secret.Finding, c SecretChoice) (vars []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.repl == nil {
		p.repl = map[string]string{}
	}
	for _, f := range found {
		switch c {
		case SecretAsIs:
			delete(p.repl, f.Value)
		case SecretByReference:
			// Registered before the variable exists, so there is no moment
			// a command could print a value nothing would take out. A value
			// too short to redact safely is not kept at all.
			if !secret.Register(f.Value) {
				p.repl[f.Value] = secret.Placeholder
				continue
			}
			env := exportSecret(f.Name, f.Value)
			p.repl[f.Value] = "$" + env
			vars = append(vars, env)
		default:
			p.repl[f.Value] = secret.Placeholder
		}
	}
	return vars
}

// exportSecret makes value a session secret under name, or under name_2 and
// so on where another value holds it, and returns the variable.
func exportSecret(name, value string) string {
	held := map[string]string{}
	for _, kv := range shell.SessionSecrets() {
		k, v, _ := strings.Cut(kv, "=")
		if v == value {
			return k
		}
		held[k] = v
	}
	env := SecretEnvName(name)
	if env == "" {
		env = SecretEnvPrefix + "SECRET"
	}
	free := env
	for n := 2; held[free] != ""; n++ {
		free = env + "_" + strconv.Itoa(n)
	}
	shell.SetSessionSecret(free, value)
	return free
}

// Written is text as it may be written down, in the prompt history say:
// Apply, and for a command that was not asked about, its credentials out.
func (p *PromptSecrets) Written(text string) string {
	if staysLocal(text) {
		for _, f := range secret.Confident(text) {
			text = strings.ReplaceAll(text, f.Value, secret.Placeholder)
		}
	}
	return p.Apply(text)
}

// Apply replaces every value the user chose not to send, longest first.
func (p *PromptSecrets) Apply(text string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.repl) == 0 {
		return text
	}
	vals := make([]string, 0, len(p.repl))
	for v := range p.repl {
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, v := range vals {
		text = strings.ReplaceAll(text, v, p.repl[v])
	}
	return text
}

// applyBlocks is Apply over a turn's text blocks, on a copy.
func (p *PromptSecrets) applyBlocks(blocks []llm.Block) []llm.Block {
	out := append([]llm.Block(nil), blocks...)
	for i := range out {
		if out[i].Type == llm.BlockText {
			out[i].Text = p.Apply(out[i].Text)
		}
	}
	return out
}
