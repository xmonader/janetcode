package agent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
)

// A side conversation is a fork the user talks to directly: it starts from
// the conversation as it is, takes several turns, and is dropped. Nothing
// it says enters the parent's history unless the user keeps an answer.

// sidePrefix is the start of the parent's next request, frozen when the
// side conversation opens. Every side request sends it unchanged and only
// appends messages, so the provider's prompt cache for the parent is
// reused.
type sidePrefix struct {
	system string
	tools  []llm.ToolDef
}

// Side is one open side conversation.
type Side struct {
	parent *Agent
	task   *Task
	kid    *subagent
	// start is where the side's own messages begin, so LastAnswer cannot
	// return something the parent's history already held.
	start int
}

// sideTools are the tools a side conversation may run. The request lists
// every tool the parent has, so that the prefix matches; the rest are
// refused when called. The list is of names and not of Mutating(), because
// several tools that change no file still change the session (the to-do
// list, the loaded tools, jobs, scheduled prompts, memory).
var sideTools = []string{
	"read_file", "read_many_files", "list_dir", "glob", "grep",
	"fetch_url", "web_search", "symbols", "diagnostics", "repo_map",
	"inspect", "introspect", "expand_output", "skill", "sessions",
}

const sideRefusal = "only reading is possible in a side conversation"

// OpenSide starts a side conversation from the conversation as it is. It
// is only safe between turns.
func (a *Agent) OpenSide() (*Side, error) {
	if a.Settings().Provider == nil {
		return nil, errors.New("no provider")
	}
	t := &Task{Parent: a}
	child, err := t.forkChild()
	if err != nil {
		return nil, err
	}
	for _, name := range child.Tools.Names() {
		tl, ok := child.Tools.Get(name)
		if ok && !tl.Mutating() && (slices.Contains(sideTools, name) || strings.HasPrefix(name, "mcp__")) {
			continue
		}
		child.Tools.Remove(name)
		child.Tools.Withhold(name, sideRefusal)
	}
	// A deferred tool runs when called by name, so none stays either.
	for _, d := range child.Tools.Deferred() {
		child.Tools.Remove(d.Name)
		child.Tools.Withhold(d.Name, sideRefusal)
	}
	for _, d := range a.toolDefs() {
		if _, ok := child.Tools.Get(d.Name); !ok {
			child.Tools.Withhold(d.Name, sideRefusal)
		}
	}
	// What is typed here is the user's prompt, so the hooks that may refuse
	// one see it as they do in the main conversation.
	child.Hooks = a.HookRunner().Guards(append([]string{hook.UserPrompt}, childHooks...)...)
	child.side = &sidePrefix{system: a.systemPrompt(), tools: a.toolDefs()}
	child.requestSessionID = a.sessionID()
	// What shapes the messages on the wire must match the parent's, or the
	// prefix differs where the history is sent.
	child.Off = maps.Clone(a.Off)
	child.sigLevel = a.sigLevel
	child.learnedImages = a.learnedImages
	child.ReasoningReplay, child.ReplayModels = a.ReasoningReplay, a.ReplayModels
	child.ReasoningChars, child.ReasoningLast = a.ReasoningChars, a.ReasoningLast
	child.Route = a.Route
	a.vision.mu.Lock()
	child.vision.name = a.vision.name
	a.vision.mu.Unlock()
	// Compacting would rewrite the copied history and pay to summarise it;
	// a side conversation that no longer fits ends with the provider's
	// error instead.
	child.UpdateSettings(func(s *Settings) { s.CompactAt = -1 })
	// It reads only, so it files nothing under the parent's checkpoints and
	// keeps no output in the parent's archive.
	child.UndoOwner, child.Archive = nil, nil
	child.forSubagent = true
	child.StallRetries = 1
	child.Prices = a.PriceOf
	t.inheritBudget(child)
	return &Side{parent: a, task: t, kid: &subagent{agent: child}, start: len(child.Messages)}, nil
}

// Ask runs one turn of the side conversation. What it cost is added to the
// session's usage. One Ask at a time.
func (s *Side) Ask(ctx context.Context, blocks []llm.Block, emit func(Event)) error {
	child := s.kid.agent
	err := child.RunBlocks(ctx, s.parent.PromptSecrets.applyBlocks(blocks), emit)
	s.task.mu.Lock()
	s.task.bill(s.kid, child)
	s.task.mu.Unlock()
	return err
}

// LastAnswer is the text of the newest reply, "" before there is one.
func (s *Side) LastAnswer() string {
	msgs := s.kid.agent.MessagesSnapshot()
	if len(msgs) <= s.start {
		return ""
	}
	return strings.TrimSpace(lastAssistantText(msgs[s.start:]))
}

// KeepNote is what keeping answer adds to the parent's context.
func (s *Side) KeepNote(answer string) string {
	return s.parent.PromptSecrets.Apply("Answer from a side conversation:\n" + answer)
}

// Keep adds note to the parent's history, for its next turn. It is only
// safe between turns.
func (s *Side) Keep(note string) { s.parent.AddHarnessContext(note) }
