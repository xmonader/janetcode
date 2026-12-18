package agent

import (
	"errors"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// Anthropic binds a thinking block's signature to the system prompt, the
// tool list and the blocks before it. A tool set that changed (an MCP
// server that came or went), a reasoning block stored without its
// signature, or a session resumed through another gateway makes every
// replay of the history a 400 about the signature, and sending the same
// history again fails the same way. The reasoning of earlier turns is
// ignored by the provider anyway, so the way out is to stop sending it.
//
// This is the inverse of the OpenAI-compatible path, where a 400 for a
// MISSING reasoning field switches replay on (see openai dialect
// replayReasoning): there the server needs the reasoning back, here it
// refuses what it was given. JANETCODE_OFF=sigrecover disables it.

// Levels of thinking removal, in the order they are tried. Each costs one
// retry and the session stays at the level it reached.
const (
	// sigKeepAll sends stored thinking as it was.
	sigKeepAll = iota
	// sigDropPrior leaves out the thinking of every turn before the one
	// in progress. The tool loop in progress keeps its thinking because
	// the provider wants the latest assistant turn to carry it.
	sigDropPrior
	// sigDropAll leaves out all stored thinking, for when the turn in
	// progress is the one whose signature is bad.
	sigDropAll
)

// isThinkingSignatureError recognises a 400 that refuses replayed
// thinking: an invalid or missing signature, or thinking blocks the
// provider says were modified. Strings are Anthropic's own, e.g.
// "messages.1.content.0: Invalid `signature` in `thinking` block" and
// "thinking blocks in the latest assistant message cannot be modified".
func isThinkingSignatureError(err error) bool {
	var se llm.StatusError
	if err == nil || !errors.As(err, &se) || se.HTTPStatus() != 400 {
		return false
	}
	msg := strings.ToLower(llm.ClassifyText(err))
	return strings.Contains(msg, "thinking") &&
		(strings.Contains(msg, "signature") || strings.Contains(msg, "cannot be modified"))
}

// recoverSignature reacts to a model call that failed with err. It
// reports true when it has widened what is left out of the request and
// the call is worth making again: the error is a signature refusal, the
// switch is on, and there is stored thinking left to drop.
func (a *Agent) recoverSignature(err error, emit func(Event)) bool {
	if a.Off["sigrecover"] || !isThinkingSignatureError(err) {
		return false
	}
	for level := a.sigLevel + 1; level <= sigDropAll; level++ {
		if _, dropped := stripThinking(a.Messages, level); dropped {
			a.sigLevel = level
			a.debugf("thinking signature refused, dropping stored thinking (level %d): %v", level, err)
			emit(Event{Kind: EvNotice, Text: "the provider refused the stored reasoning's signature; sending the history without it for the rest of the session"})
			return true
		}
	}
	return false
}

// withoutThinking is msgs as the session's level says it should be sent.
func (a *Agent) withoutThinking(msgs []llm.Message) []llm.Message {
	if a.sigLevel == sigKeepAll {
		return msgs
	}
	out, _ := stripThinking(msgs, a.sigLevel)
	return out
}

// stripThinking returns msgs without stored thinking blocks at the given
// level, and whether any were dropped. msgs is not changed: the history
// and the session log keep the reasoning, only the request loses it. An
// assistant message left with nothing is dropped whole.
func stripThinking(msgs []llm.Message, level int) ([]llm.Message, bool) {
	cut := len(msgs)
	if level == sigDropPrior {
		// The turn in progress starts at the last user message that is
		// not the answer to a tool call.
		cut = 0
		for i, m := range msgs {
			if m.Role == llm.RoleUser && !onlyToolResults(m) {
				cut = i
			}
		}
	}
	out := make([]llm.Message, 0, len(msgs))
	dropped := false
	for i, m := range msgs {
		if i < cut && m.Role == llm.RoleAssistant && hasThinking(m) {
			blocks := make([]llm.Block, 0, len(m.Blocks))
			for _, b := range m.Blocks {
				if b.Type != llm.BlockThinking {
					blocks = append(blocks, b)
				}
			}
			dropped = true
			if len(blocks) == 0 {
				continue
			}
			m.Blocks = blocks
		}
		out = append(out, m)
	}
	if !dropped {
		return msgs, false
	}
	return out, true
}

func hasThinking(m llm.Message) bool {
	for _, b := range m.Blocks {
		if b.Type == llm.BlockThinking {
			return true
		}
	}
	return false
}

func onlyToolResults(m llm.Message) bool {
	if len(m.Blocks) == 0 {
		return false
	}
	for _, b := range m.Blocks {
		if b.Type != llm.BlockToolResult {
			return false
		}
	}
	return true
}
