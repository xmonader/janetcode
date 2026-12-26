// The earlier prompts of the live conversation that it can be rewound to,
// for the terminal's esc esc list. Choosing one is RewindBeforeUser, the
// same cut the web's "Edit & resend" makes; this file only says which
// messages are prompts the user sent and what each one said.
package agent

import (
	"slices"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/cron"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// RewindPrompt is one earlier prompt the conversation can be cut before.
type RewindPrompt struct {
	N    int       // ordinal among typed messages, what RewindBeforeUser takes
	Turn int       // the turn it started; 0 when the log no longer says
	When time.Time // zero when the log does not say
	Text string    // as it goes back into the composer
}

// promptRecord is what the log says about a message that opened a turn.
type promptRecord struct {
	turn  int
	when  time.Time
	texts []string // more than one after a cancelled prompt was added to
}

// RewindPrompts lists the prompts still in the conversation, oldest first,
// and whether a compaction has folded earlier ones away. A message is a
// prompt when it opened a turn: a shell command's output shared between
// turns is typed text to the history too, but nobody would edit and resend
// it. Goal and /loop rounds are left out, since the harness sent them.
func (a *Agent) RewindPrompts() (prompts []RewindPrompt, compacted bool) {
	var events []session.Event
	if a.Log != nil {
		events = a.logEvents()
	}
	origin, known, firstTurn, compacted := promptRecords(events)
	seqs := session.CurrentSeqs(events)
	msgs := a.MessagesSnapshot()
	if len(seqs) != len(msgs) {
		seqs = nil // the log and the conversation disagree: go by the text
	}
	n := 0
	for i, m := range msgs {
		if !session.RealUser(m) {
			continue
		}
		n++
		typed := typedTexts(m)
		if len(typed) == 0 {
			continue
		}
		var rec promptRecord
		ok := false
		if seqs != nil {
			rec, ok = origin[seqs[i]]
		}
		if !ok {
			// A compaction that had to log the kept messages again leaves
			// only their text to know them by.
			for _, t := range typed {
				if known[t] {
					rec.texts = append(rec.texts, t)
				}
			}
			// What is older than the first turn on record (an imported
			// conversation, or no log at all) has no turn to go by.
			if len(rec.texts) == 0 && (firstTurn == 0 || seqs != nil && seqs[i] < firstTurn) {
				rec.texts = typed[len(typed)-1:]
			}
		}
		var parts []string
		for _, t := range rec.texts {
			if !harnessPrompt(t) {
				parts = append(parts, withoutAttachments(t))
			}
		}
		if len(parts) == 0 {
			continue
		}
		prompts = append(prompts, RewindPrompt{N: n, Turn: rec.turn, When: rec.when, Text: strings.Join(parts, "\n\n")})
	}
	return prompts, compacted
}

// promptRecords reads the log for the messages that opened a turn, keyed by
// every seq each has lived under (a message rewritten in place gets a new
// one). known holds their texts, firstTurn the seq of the first turn.
func promptRecords(events []session.Event) (origin map[int]promptRecord, known map[string]bool, firstTurn int, compacted bool) {
	origin, known = map[int]promptRecord{}, map[string]bool{}
	opening := 0 // the turn whose prompt comes next
	for _, e := range events {
		switch e.Type {
		case session.TypeCompactSummary:
			compacted = true
		case session.TypeTurnStart:
			if firstTurn == 0 {
				firstTurn = e.Seq
			}
			opening = e.Turn
			if strings.HasPrefix(e.Reason, "resume:") {
				opening = 0 // a continuation has no prompt of its own
			}
		case session.TypeAssistant, session.TypeToolCall, session.TypeTurnEnd:
			if e.SurfaceOp != session.SurfaceOpReplace {
				opening = 0
			}
		case session.TypeUserMessage:
			if !e.Surface || e.Message == nil {
				continue
			}
			var prior promptRecord
			had := false
			if e.SurfaceOp == session.SurfaceOpReplace && len(e.Replaces) == 1 {
				prior, had = origin[e.Replaces[0]]
			}
			typed := typedTexts(*e.Message)
			if opening == 0 || len(typed) == 0 {
				if had {
					origin[e.Seq] = prior
				}
				continue
			}
			text := typed[len(typed)-1] // the prompt is appended last
			rec := promptRecord{turn: opening, when: e.Time}
			// A prompt that joined a cancelled one is cut with it, so both
			// come back.
			for _, t := range prior.texts {
				if t != text && slices.Contains(typed, t) {
					rec.texts = append(rec.texts, t)
				}
			}
			rec.texts = append(rec.texts, text)
			origin[e.Seq] = rec
			known[text] = true
			opening = 0
		}
	}
	return origin, known, firstTurn, compacted
}

// typedTexts are the blocks of a user message that are not the harness's.
func typedTexts(m llm.Message) []string {
	if m.Role != llm.RoleUser {
		return nil
	}
	var out []string
	for _, b := range m.Blocks {
		if b.Type != llm.BlockText || b.Synthetic || session.HarnessNote(strings.TrimSpace(b.Text)) {
			continue
		}
		if strings.HasPrefix(b.Text, "[repository map:") || strings.HasPrefix(b.Text, "<hook-context>") || strings.HasPrefix(b.Text, "<skill name=") {
			continue
		}
		out = append(out, b.Text)
	}
	return out
}

// harnessPrompt reports a turn's prompt that the harness sent by itself.
func harnessPrompt(text string) bool {
	goal := (strings.HasPrefix(text, goalContinueLead) || strings.HasPrefix(text, goalStartLead)) && strings.Contains(text, "\n(This is round ")
	return goal || strings.Contains(text, cron.Rules)
}

// withoutAttachments drops what @path mentions appended to a prompt: the
// mentions are still in the text and attach again when it is resent.
func withoutAttachments(text string) string {
	if before, _, ok := strings.Cut(text, "\n\n<attached path=\""); ok && strings.Contains(before, "@") {
		return before
	}
	return text
}

// RewindFilesTurn is the turn to hand "/undo turn" so the files go back to
// how they stood before turn: that turn, or the first later one that
// changed something. 0 when no checkpoint covers it.
func (a *Agent) RewindFilesTurn(turn int) int {
	turns := a.RestorableTurns()
	if turn <= 0 || len(turns) == 0 {
		return 0
	}
	// With the stack full, older checkpoints have been trimmed, and what
	// those turns changed can no longer be put back.
	if turn < turns[0] && len(turns) >= maxCheckpoints {
		return 0
	}
	for _, t := range turns {
		if t >= turn {
			return t
		}
	}
	return 0
}
