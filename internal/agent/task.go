package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/persona"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
	"github.com/xmonader/janetcode/internal/team"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// Task is a tool that runs a subagent: a fresh conversation with the same
// model and the parent's read-only tools, which explores or researches and
// returns a report. It never modifies files, so several can run at once.
type Task struct {
	Parent *Agent
	// MaxIterations bounds the child's tool rounds. Zero means 25.
	MaxIterations int
	// Profiles, when set, supplies custom subagent definitions selectable
	// with the agent parameter.
	Profiles func() []agentprofile.Profile
	// Personas, when set, supplies the behavioural overlays selectable
	// with the persona parameter, and the files it skipped.
	Personas func() ([]persona.Persona, []string)
	// Root is the project directory; editing subagents check it out into
	// a git worktree and return their changes as a patch.
	Root string
	// Models, when set, resolves a model name to the provider that serves
	// it, so a job can be given to a different model than the one running
	// the session: a cheap one to read a lot of code, a strong one for
	// the part that has to be right. Without it the model parameter is
	// refused rather than silently ignored.
	Models func(model string) (llm.Provider, string, error)
	// Aliases, when set, names the user's model aliases for the model
	// parameter's description.
	Aliases func() []string
	// ReadOnlyStreamIdle is how long a read-only subagent's streamed call
	// may produce nothing before it is ended (and asked again once). It
	// can only shorten the provider's own stream_idle_timeout. Zero means
	// DefaultReadOnlyStreamIdle; negative leaves the provider's bound.
	ReadOnlyStreamIdle time.Duration

	mu sync.Mutex
	// running counts the fork goroutines that outlive the tool call that
	// started them, so Close can wait for them rather than just cancelling.
	running  sync.WaitGroup
	usage    llm.Usage
	children map[string]*subagent
	order    []string // insertion order, for eviction
	nextID   int
	life     context.Context
	stop     context.CancelFunc
	// mergeMu serialises merge-backs (see occmerge.go), and merged says
	// one wrote to the project since the parent last looked.
	mergeMu sync.Mutex
	merged  atomic.Bool
	// saveFailed is set once a subagent's conversation could not be
	// saved, so it is said only once (see task_resume.go).
	saveFailed atomic.Bool
	// team is the latest agent team, teamReports what ended teams have to
	// say, and teamNotice where a running one's progress goes (team.go).
	team        *teamRun
	teamStart   sync.Mutex
	teamReports []string
	teamNotice  func(string)
	adhoc       *team.Spec // the latest team described in a tool call
	// Teams supplies the team files, TeamDir is the config directory
	// /team save writes in, and TeamForeground runs a team inside the
	// call that starts it, for a run with nobody to come back to.
	Teams          func() []team.File
	TeamDir        string
	TeamForeground bool
}

// maxChildren bounds how many subagents stay continuable. Each holds its
// whole transcript (and, when it edits, a checked-out worktree), so a
// session that delegates all day does not keep every one of them alive.
const maxChildren = 8

// subagent is a continuable child: the agent, the usage already billed to
// the parent, and the worktree it edits in (nil for read-only subagents).
type subagent struct {
	agent *Agent
	wt    *worktree
	seen  llm.Usage

	// attempt is the id of the attempt now running (see attempts.go).
	attempt string

	desc    string
	started time.Time
	done    bool
	// collecting is set while the tool call that ran the child still reads
	// its result: the report, the merge-back, the worktree's patch. The
	// child is done by then, but it may not be evicted or run again yet.
	collecting bool
	// last is the most recent thing the child was seen doing, kept so a
	// UI can answer "what is it up to" without waiting for the report.
	last string
	fork bool
	// report is what a finished background fork has to say, held until
	// FinishedForks hands it to the parent turn. Empty once reported.
	report string
	// cancel stops this child's Run. Nil until the run has a context.
	cancel context.CancelFunc
	// queued are messages waiting to run as this child's later turns
	// (send_subagent_message, delivery queue); sent counts every message
	// ever sent to it, for the quota.
	queued []string
	sent   int
	// saved is what is kept on disk so the child can be continued after
	// a restart; nil for one that cannot be (see task_resume.go).
	saved *savedChild
	// member is set for a member of the latest agent team.
	member *teamMember
}

// ChildInfo is a live snapshot of one subagent for status lines, /agents
// and the web workspace panel.
type ChildInfo struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Started     time.Time `json:"started"`
	Done        bool      `json:"done"`
	Last        string    `json:"last"`
	Editing     bool      `json:"editing"`
	Fork        bool      `json:"fork"`
	Usage       llm.Usage `json:"usage"`
}

// Children lists subagents started from this parent, oldest first.
func (t *Task) Children() []ChildInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ChildInfo, 0, len(t.order))
	for _, id := range t.order {
		c := t.children[id]
		if c == nil {
			continue
		}
		out = append(out, childInfoLocked(id, c))
	}
	return out
}

func childInfoLocked(id string, c *subagent) ChildInfo {
	return ChildInfo{
		ID: id, Description: c.desc, Started: c.started, Done: c.done,
		Last: c.last, Editing: c.wt != nil, Fork: c.fork, Usage: c.agent.UsageSnapshot(),
	}
}

// ChildStep is one line of a subagent's own conversation, for a UI that
// shows what it did rather than only that it is running.
type ChildStep struct {
	Kind    string `json:"kind"` // prompt, think, text, tool, now
	Name    string `json:"name,omitempty"`
	Text    string `json:"text,omitempty"`
	Result  string `json:"result,omitempty"`
	OK      bool   `json:"ok"`
	Pending bool   `json:"pending,omitempty"`
}

// ChildLog is a live snapshot of one subagent, including a copy of its
// messages so a UI can render the transcript without holding the lock.
type ChildLog struct {
	ChildInfo
	Messages []llm.Message
}

// ChildLog returns one continuable subagent and a copy of its transcript.
func (t *Task) ChildLog(id string) (ChildLog, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id = t.memberIDLocked(id)
	c := t.children[id]
	if c == nil {
		return ChildLog{}, false
	}
	// A fork is still running on its own goroutine: its history is taken
	// through the agent's own lock, not read from under it.
	return ChildLog{ChildInfo: childInfoLocked(id, c), Messages: c.agent.MessagesSnapshot()}, true
}

// Steps walks the child's messages into display order: the brief, each
// thought and answer, each tool call with its result, and what it is
// doing now if it has not finished.
func (c ChildLog) Steps() []ChildStep {
	results := map[string]llm.Block{}
	for _, msg := range c.Messages {
		for _, b := range msg.Blocks {
			if b.Type == llm.BlockToolResult {
				results[b.ToolUseID] = b
			}
		}
	}
	var out []ChildStep
	for _, msg := range c.Messages {
		switch msg.Role {
		case llm.RoleUser:
			if t := strings.TrimSpace(msg.TypedText()); t != "" {
				out = append(out, ChildStep{Kind: "prompt", Text: t})
			}
		case llm.RoleAssistant:
			for _, b := range msg.Blocks {
				switch b.Type {
				case llm.BlockThinking:
					if t := strings.TrimSpace(b.Text); t != "" {
						out = append(out, ChildStep{Kind: "think", Text: t})
					}
				case llm.BlockText:
					if t := strings.TrimSpace(b.Text); t != "" {
						out = append(out, ChildStep{Kind: "text", Text: t})
					}
				case llm.BlockToolUse:
					st := ChildStep{Kind: "tool", Name: b.Name, Text: briefInput(string(b.Input)), Pending: true}
					if res, ok := results[b.ID]; ok {
						st.Pending = false
						st.OK = !res.IsError
						st.Result = res.Text
					}
					out = append(out, st)
				}
			}
		}
	}
	if !c.Done && c.Last != "" {
		out = append(out, ChildStep{Kind: "now", Text: c.Last})
	}
	return out
}

func (*Task) Name() string { return "task" }
func (t *Task) Description() string {
	d := "Delegate a self-contained job to a subagent that has its own context window: exploring an unfamiliar area of the codebase, tracing how something works, or gathering facts across many files. By default it can read, list, glob, grep and fetch URLs but cannot edit files or run commands; with edit: true it works in an isolated git worktree and returns its changes as a patch for you to apply. With fork: true it inherits this conversation's history, the same tools (except it cannot fork again), and runs in the background; continue it by id. Give it a complete brief with what to find and what to report back; it returns only its final report. Call several in one turn to work in parallel. Pass tools to restrict it to a few named tools when the job is narrow (fewer schemas, cheaper and more focused). Whether its mutating calls ask the user is not a call parameter: it comes from the agent profile's approval setting (approval: bubble in .janetcode/agents/<name>.md)."
	if ps := t.profiles(); len(ps) > 0 {
		var names []string
		for _, p := range ps {
			names = append(names, p.Name+" ("+p.Description+")")
		}
		d += " Custom agents, selectable with agent: " + strings.Join(names, "; ") + "."
	}
	if t.Personas != nil {
		ps, _ := t.Personas()
		var names []string
		for _, p := range ps {
			names = append(names, p.Name+" ("+p.Summary()+")")
		}
		if len(names) > 0 {
			d += " Personas, selectable with persona: " + strings.Join(names, "; ") + "."
		}
	}
	return d
}

func (t *Task) profiles() []agentprofile.Profile {
	var user []agentprofile.Profile
	if t.Profiles != nil {
		user = t.Profiles()
	}
	return agentprofile.MergeProfiles(agentprofile.Builtins(), user)
}
func (*Task) Mutating() bool { return false }
func (t *Task) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{
"description":{"type":"string","description":"Short label for what the subagent is doing (shown to the user)"},
"prompt":{"type":"string","description":"The full brief: goal, where to look, and exactly what to report"},
"tools":{"type":"array","items":{"type":"string"},"description":"Optional: only these read-only tools are given to the subagent, e.g. [\"grep\",\"read_file\"]; list_dir and glob come with read_file"},
"agent":{"type":"string","description":"Optional: name of a subagent profile. explore and general are built in (read-only); others come from .janetcode/agents/<name>.md"},
"edit":{"type":"boolean","description":"Optional: let the subagent edit files and run commands in an isolated git worktree of the project. Its changes come back as a patch (also saved to a file) for you to review and apply with git apply; the real tree is untouched."},
"model":{"type":"string","description":` + t.modelParamJSON() + `},
"continue":{"type":"string","description":"Optional: id of a previous subagent to send another prompt. Omit prompt to list ids."},
"cancel":{"type":"string","description":"Optional: id of a running subagent to stop. The parent should use this when the user says to cancel that child."},
"steer":{"type":"string","description":"Optional: id of a running subagent to inject a note into, delivered before its next model call. prompt is the note."},
"fork":{"type":"boolean","description":"Optional: inherit this conversation's history and tools, run in the background, and return an id immediately. Cannot nest, and cannot be combined with edit."},
"persona":{"type":"string","description":"Optional: name of a persona, a tone/output-format/contract overlay on the subagent's prompt (see the list in this tool's description). Unknown names fail."}},
"additionalProperties":false}`)
}

// ChildIDs lists continuable subagents started from this parent.
func (t *Task) ChildIDs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.order...)
}

// Close cancels the forks still running, waits for them, and removes the
// worktrees of every editing subagent. Call it when the parent session
// ends. It is safe to call twice, and it never waits past ctx: a fork
// wedged in a provider call must not hold the process open.
func (t *Task) Close(ctx context.Context) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stop != nil {
		t.stop()
		t.stop = nil
		t.life = nil
	}
	kids := t.children
	t.children, t.order = nil, nil
	run := t.team
	t.team, t.teamReports = nil, nil
	t.mu.Unlock()
	if run != nil {
		_ = run.engine.Stop()
	}
	t.Wait(ctx)
	for _, c := range kids {
		if c.wt != nil && c.member == nil {
			c.wt.remove(ctx)
		}
	}
	// The team's checkout goes once its patch has been saved from it.
	if run != nil && run.wt != nil {
		select {
		case <-run.done:
			run.wt.remove(ctx)
		default:
		}
	}
}

// Wait blocks until every background fork has returned, or until ctx is
// done. It reports whether they all finished.
func (t *Task) Wait(ctx context.Context) bool {
	if t == nil {
		return true
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.running.Wait()
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func (t *Task) sessionCtx() context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.life == nil {
		t.life, t.stop = context.WithCancel(context.Background())
	}
	return t.life
}

// Cancel stops one running subagent. The parent model uses task
// cancel=<id>; the user uses /agents cancel <id>.
func (t *Task) Cancel(id string) error {
	if t == nil {
		return fmt.Errorf("no task tool")
	}
	id = t.memberID(id)
	if m := t.runningMember(id); m != nil {
		return m.run.engine.Dismiss(m.name, false)
	}
	// done and cancel are written by the goroutine running the child, so
	// both are read under the lock that goroutine takes.
	t.mu.Lock()
	kid := t.children[id]
	var (
		cancel context.CancelFunc
		done   bool
	)
	if kid != nil {
		cancel, done = kid.cancel, kid.done
	}
	t.mu.Unlock()
	if kid == nil {
		return fmt.Errorf("no subagent %q", id)
	}
	if done {
		return fmt.Errorf("subagent %s already finished", id)
	}
	if cancel == nil {
		return fmt.Errorf("subagent %s is not running", id)
	}
	cancel()
	return nil
}

// SteerChild injects a note into a running child before its next model
// call. This is mid-turn interjection, not a new continue turn.
func (t *Task) SteerChild(id, text string) error {
	return t.steerChild(id, text, (*Agent).Steer)
}

// steerChild is SteerChild with the way the note is queued: the model's
// own steer is not the user speaking.
func (t *Task) steerChild(id, text string, send func(*Agent, string)) error {
	if t == nil {
		return fmt.Errorf("no task tool")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("steer needs a prompt")
	}
	id = t.memberID(id)
	if m := t.runningMember(id); m != nil {
		_, err := m.run.engine.Message(m.name, t.Parent.PromptSecrets.Apply(text), false)
		return err
	}
	t.mu.Lock()
	kid := t.children[id]
	done := kid != nil && kid.done
	t.mu.Unlock()
	if kid == nil {
		return fmt.Errorf("no subagent %q", id)
	}
	if done {
		return fmt.Errorf("subagent %s already finished; use continue", id)
	}
	if kid.agent == nil {
		return fmt.Errorf("subagent %s has no agent", id)
	}
	send(kid.agent, text)
	return nil
}

func (t *Task) bindChildCtx(parent context.Context, kid *subagent, minutes int) context.Context {
	ctx, cancel := context.WithCancel(parent)
	if minutes > 0 {
		var timeoutCancel context.CancelFunc
		ctx, timeoutCancel = context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
		outer := cancel
		cancel = func() { timeoutCancel(); outer() }
	}
	t.mu.Lock()
	kid.cancel = cancel
	t.mu.Unlock()
	return ctx
}

func (t *Task) releaseChild(kid *subagent) {
	t.mu.Lock()
	cancel := kid.cancel
	kid.cancel = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// remember registers a continuable subagent, evicting the oldest finished
// one (and its worktree) once there are too many.
func (t *Task) remember(ctx context.Context, id string, c *subagent) {
	t.mu.Lock()
	t.addLocked(id, c)
	t.mu.Unlock()
	t.evict(ctx)
}

func (t *Task) addLocked(id string, c *subagent) {
	if t.children == nil {
		t.children = map[string]*subagent{}
	}
	t.children[id] = c
	t.order = append(t.order, id)
}

// evict retires one child when there are more than maxChildren.
//
// Only a finished child may be evicted. task is not a mutating tool, so
// several calls run in parallel goroutines and a background fork outlives
// the call that started it: evicting by age alone could remove the
// worktree an editing subagent was still working in, and drop the only
// handle by which a running fork could be cancelled. When every child is
// still running the list is left over its bound until one of them ends.
func (t *Task) evict(ctx context.Context) {
	t.mu.Lock()
	var evicted *subagent
	// A team's members are kept until the next team, and push nobody out.
	count := 0
	for _, id := range t.order {
		if kid := t.children[id]; kid == nil || kid.member == nil {
			count++
		}
	}
	if count > maxChildren {
		for i, old := range t.order {
			kid := t.children[old]
			// A finished fork whose report the parent has not collected
			// yet is kept too: FinishedForks reads it from here.
			if kid == nil || (kid.member == nil && kid.done && !kid.collecting && kid.report == "") {
				t.order = append(t.order[:i:i], t.order[i+1:]...)
				evicted = kid
				delete(t.children, old)
				break
			}
		}
	}
	t.mu.Unlock()
	if evicted != nil && evicted.wt != nil {
		// Cleanup, so it outlives a cancelled caller — but on the
		// caller's context all the same, and bounded: `git worktree
		// remove` on a checkout something else is holding can block for
		// as long as it likes, and this used to run on a
		// context.Background() with no deadline at all.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), evictTimeout)
		defer cancel()
		evicted.wt.remove(rctx)
	}
}

// evictTimeout bounds the git work that removing an evicted subagent's
// worktree does.
const evictTimeout = 2 * time.Minute

// Usage is the total spent by subagents so far.
func (t *Task) Usage() llm.Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.usage
}

func (t *Task) Run(ctx context.Context, input json.RawMessage) (out string, runErr error) {
	var in TaskInput
	if err := json.Unmarshal(input, &in); err != nil {
		return "", fmt.Errorf("bad input: %w", err)
	}
	if id := strings.TrimSpace(in.Cancel); id != "" {
		if err := t.Cancel(id); err != nil {
			return "", err
		}
		return "cancelled " + id, nil
	}
	if id := strings.TrimSpace(in.Steer); id != "" {
		if err := t.steerChild(id, in.Prompt, (*Agent).Relay); err != nil {
			return "", err
		}
		return "steering " + id, nil
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return "", fmt.Errorf("prompt must not be empty")
	}
	if t.Parent == nil {
		return "", fmt.Errorf("task tool has no parent agent")
	}
	// The prompt as the call gave it, before anything is added to it.
	given := in.Prompt
	if in.Fork && in.Continue != "" {
		in.Fork = false
	}
	if in.Continue != "" {
		in.Continue = t.memberID(in.Continue)
		if m := t.runningMember(in.Continue); m != nil {
			return "", fmt.Errorf("%s belongs to the running team %s; send it a message instead", m.name, m.run.name)
		}
	}
	if in.Fork && in.Edit {
		return "", fmt.Errorf("fork cannot be combined with edit: a fork inherits the session, an editing subagent uses a worktree")
	}
	if in.Fork && t.Parent.Forked {
		return "", fmt.Errorf("a fork cannot spawn another fork")
	}
	var profile *agentprofile.Profile
	if in.Agent != "" {
		if profile = t.profile(in.Agent); profile == nil {
			return "", fmt.Errorf("no custom agent named %q", in.Agent)
		}
		if len(in.Tools) == 0 {
			in.Tools = profile.Tools
		}
	}
	// A persona is looked up before anything is built and a miss is an
	// error: a subagent that was asked to behave a certain way does not
	// start behaving another.
	var pers *persona.Persona
	if in.Persona != "" && in.Continue == "" {
		var ps []persona.Persona
		if t.Personas != nil {
			ps, _ = t.Personas()
		}
		p, perr := persona.Find(ps, in.Persona)
		if perr != nil {
			return "", perr
		}
		pers = &p
	}
	// A model named for the child is resolved to the exact id and the
	// backend serving it, which may not be the one running this session.
	// Refusing is better than running another model — and it is resolved
	// here, before anything is built, because an editing job checks the
	// project out first and a later refusal would leave that worktree and
	// its base snapshot behind with nothing holding them.
	var routedProv llm.Provider
	var routedModel string
	if in.Continue == "" {
		prov, resolved, err := t.childModel(in.Model, profile, pers)
		if err != nil {
			return "", err
		}
		routedProv, routedModel = prov, resolved
	} else if in.Model != "" {
		// Kept to say so if the continued child runs another.
		_, resolved, err := t.ResolveModel(in.Model)
		if err != nil {
			return "", err
		}
		routedModel = resolved
	}
	var kid *subagent
	var err error
	var childID string
	if in.Continue != "" {
		t.mu.Lock()
		_, known := t.children[in.Continue]
		t.mu.Unlock()
		// Not in memory: it may have been saved by a process that has
		// since exited.
		var restored *subagent
		var note string
		if !known {
			if restored, note, err = t.restore(in.Continue); err != nil {
				return "", err
			}
		}
		t.mu.Lock()
		kid = t.children[in.Continue]
		added := kid == nil && restored != nil
		if other := cmp.Or(kid, restored); other != nil && routedModel != "" {
			if has := other.agent.Settings().Model; has != routedModel {
				t.mu.Unlock()
				return "", fmt.Errorf("subagent %s runs on %s and a continued one keeps its model; start a new task for %s", in.Continue, has, routedModel)
			}
		}
		if added {
			kid = restored
			t.addLocked(in.Continue, kid)
		}
		running := kid != nil && (!kid.done || kid.collecting)
		last := ""
		if kid != nil {
			last = kid.last
		}
		// Claimed here, under the same lock as the check: task calls run
		// in parallel, and a claim taken later (after the start hook,
		// which runs a command) let two continues of one finished child
		// both pass the check and drive the same agent at once — and let
		// a concurrent remember evict it, worktree and all, as finished
		// while this call was about to run it.
		if kid != nil && !running {
			kid.done = false
			kid.last = "starting"
			// Messages queued for it while it was busy run first, as
			// part of this turn.
			if len(kid.queued) > 0 {
				in.Prompt = strings.Join(kid.queued, "\n\n") + "\n\n" + in.Prompt
				kid.queued = nil
			}
		}
		t.mu.Unlock()
		if kid == nil {
			return "", t.noSubagent(in.Continue)
		}
		if running {
			return fmt.Sprintf("subagent %s is still running (%s); wait or watch with /agents", in.Continue, last), nil
		}
		childID = in.Continue
		if added {
			// Claimed above, so it is not the one evicted.
			t.evict(ctx)
			// What the process that died had spent and never billed.
			t.billRestored(kid)
			if note != "" {
				t.Parent.emitter()(Event{Kind: EvNotice, Text: note})
				defer func() {
					if runErr == nil {
						out = "[" + note + "]\n\n" + out
					}
				}()
			}
			if in.Description == "" {
				in.Description = kid.desc
			}
			// Its time limit comes with its profile, as for a new one.
			if name := kid.saved.Agent; name != "" {
				profile = t.profile(name)
			}
		}
	} else if in.Fork {
		ag, ferr := t.forkChild()
		if ferr != nil {
			return "", ferr
		}
		kid = &subagent{agent: ag, fork: true}
	} else if in.Edit {
		// Read under the lock SetRoot writes it under: /cd moves it from
		// a front-end goroutine while a turn may be starting this job.
		t.mu.Lock()
		root := t.Root
		t.mu.Unlock()
		if root == "" {
			return "", fmt.Errorf("editing subagents are not available: no project root")
		}
		// The worktree outlives this call: the subagent is continuable, and
		// a continued run reads and edits the same checkout. Close (or
		// eviction) removes it.
		wt, werr := newWorktree(ctx, root)
		if werr != nil {
			return "", werr
		}
		ag, cerr := t.editingChild(wt, profile)
		if cerr != nil {
			wt.remove(ctx)
			return "", cerr
		}
		kid = &subagent{agent: ag, wt: wt}
	} else {
		ag, cerr := t.child(in.Tools, profile)
		if cerr != nil {
			return "", cerr
		}
		kid = &subagent{agent: ag}
	}
	if profile != nil && in.Continue == "" {
		kid.agent.System += "\n\n# Agent: " + profile.Name + "\n" + profile.Body
	}
	if pers != nil {
		kid.agent.System += "\n\n" + pers.Block()
		if pers.Effort != "" {
			kid.agent.UpdateSettings(func(s *Settings) { s.Effort = pers.Effort })
		}
	}
	if routedProv != nil && in.Continue == "" {
		// The child was built with the session's window; on another model
		// it compacts and guards oversized output by that model's own.
		window := t.Parent.WindowOf(routedModel)
		kid.agent.UpdateSettings(func(s *Settings) {
			s.Provider, s.Model, s.ContextWindow = routedProv, routedModel, window
		})
	}
	// After the model is settled: its window sizes what one search loads.
	// A fork and an editing child have their tools already, and a continued
	// child keeps the ones it has.
	if in.Continue == "" && !in.Fork && !in.Edit && len(in.Tools) == 0 {
		t.offerSearch(kid.agent, profile)
	}
	t.inheritBudget(kid.agent)
	if childID == "" {
		used := t.usedIDs()
		t.mu.Lock()
		t.nextID = max(t.nextID, used) + 1
		childID = fmt.Sprintf("task-%d", t.nextID)
		t.mu.Unlock()
		t.remember(ctx, childID, kid)
	}
	child, wt := kid.agent, kid.wt
	child.forSubagent = true
	child.StallRetries = 1
	kind := subagentKind(kid, profile)
	if kid.saved != nil && profile == nil {
		kind = kid.saved.Kind
	}
	if childID != in.Continue && kid.wt == nil && !kid.fork {
		kid.saved = t.newSaved(childID, in.Description, kind, profile, pers)
		if kid.saved != nil {
			kid.saved.Brief = given
		}
	}
	kid.saved.noteCall(ctx, given)
	t.saveSteps(kid)
	in.Prompt += t.Parent.subagentStartHook(ctx, childID, kind)
	start := time.Now()
	// The intent is on disk before the child starts: if this process dies
	// mid-run, resume finds the attempt open (see ReconcileAttempts).
	attempt := Attempt{Child: childID, Desc: in.Description, Kind: kind, Edit: wt != nil, Fork: kid.fork, Turn: t.Parent.turnN, Mode: t.Parent.PermMode()}
	if wt != nil {
		attempt.Worktree = wt.Dir
	}
	attemptID := t.Parent.Attempts.Begin(attempt)
	if kid.fork {
		child.attemptTag = attemptID
	}
	t.mu.Lock()
	kid.attempt = attemptID
	kid.desc = in.Description
	kid.started = start
	kid.done = false
	kid.last = "starting"
	t.mu.Unlock()
	emit := func(ev Event) {
		t.mu.Lock()
		defer t.mu.Unlock()
		switch ev.Kind {
		case EvToolRun:
			if ev.Call != nil {
				kid.last = ev.Call.Name + " " + briefInput(string(ev.Call.Input))
			}
		case EvPhase:
			kid.last = ev.Text
		}
	}
	minutes := 0
	if profile != nil {
		minutes = profile.MaxMinutes
	}
	if kid.fork && in.Continue == "" {
		// A fork must outlive this tool call: the parent turn continues
		// and the child is watched with /agents. The session context is
		// cancelled from Close, so quitting the TUI stops it. Cancel(id)
		// stops just this child.
		t.runBackground(kid, childID, kind, in.Description, in.Prompt, minutes, "fork", start, emit)
		return fmt.Sprintf("started fork %q id=%s in the background; watch with /agents, continue with task continue=%s, cancel with task cancel=%s", in.Description, childID, childID, childID), nil
	}
	runCtx := t.bindChildCtx(ctx, kid, minutes)
	if wt == nil {
		runCtx = llm.WithStreamIdle(runCtx, t.readOnlyIdle())
	}
	defer t.releaseChild(kid)
	err = child.Run(runCtx, in.Prompt, emit)
	t.Parent.subagentStopHook(childID, kind, child)
	// Deferred, so it runs after the bill and before the child can be
	// claimed again.
	finished := err == nil
	settle := func() {
		t.mu.Lock()
		billed := kid.seen
		t.mu.Unlock()
		t.settle(kid, billed, finished)
	}
	t.mu.Lock()
	kid.done, kid.collecting = true, true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		kid.collecting = false
		t.mu.Unlock()
	}()
	defer settle()
	defer func() { t.Parent.Attempts.Finish(attemptID, attemptOutcome(err, ctx, runCtx), errText(err)) }()
	if err != nil && ctx.Err() == nil && runCtx.Err() != nil {
		t.mu.Lock()
		t.bill(kid, child)
		t.mu.Unlock()
		if runCtx.Err() == context.DeadlineExceeded && minutes > 0 {
			report := lastAssistantText(child.Messages)
			if strings.TrimSpace(report) == "" {
				report = "(the subagent ran out of time before reporting anything)"
			}
			return fmt.Sprintf("%s\n\n[subagent %q id=%s%s stopped after its %d-minute budget; continue it with task continue=%s]", report, in.Description, childID, t.ranOn(child), minutes, childID), nil
		}
		return fmt.Sprintf("cancelled %s", childID), nil
	}
	// Usage is cumulative over the subagent's life, so only what this
	// exchange added is billed to the parent.
	t.mu.Lock()
	t.bill(kid, child)
	t.mu.Unlock()
	var report string
	partial := false
	if err != nil {
		label, ok := partialLabel(err)
		if !ok {
			// Any other failure (a provider error, say) still cost the
			// parent the child's tokens: keep what it found, if anything.
			if !childDidWork(child) {
				return "", fmt.Errorf("subagent%s failed after %s: %w", t.ranOn(child), time.Since(start).Round(time.Millisecond), err)
			}
			report := partialFindings(child, fmt.Sprintf("failed (%v)", err), err)
			return fmt.Sprintf("%s\n\n[subagent %q id=%s%s failed after %s; continue it with task continue=%s]", report, in.Description, childID, t.ranOn(child), time.Since(start).Round(time.Millisecond), childID), nil
		}
		// The parent paid for the whole run; hand back what it found
		// instead of an error with nothing in it.
		partial = true
		report = partialFindings(child, label, err)
	} else {
		report = lastAssistantText(child.Messages)
		if strings.TrimSpace(report) == "" {
			report = "(the subagent finished without a report)"
		}
		report = t.Parent.checkSubagentReport(report, childID, child)
	}
	// With merge-back on, the harness merges the work into the project
	// itself (see occmerge.go); settled is false when it declined, and the
	// patch goes back the old way with the reason in front of it.
	settled := false
	// A team's checkout is never merged by itself.
	if wt != nil && !partial && kid.member == nil && t.Parent.SubagentMergeOn() {
		var note string
		note, settled = t.mergeBack(runCtx, childID, kid, in.Description, emit)
		switch {
		case settled:
			// A repair round ends with a report of its own.
			if r := lastAssistantText(child.Messages); strings.TrimSpace(r) != "" && r != report {
				report += "\n\nAfter the merge repair round:\n" + r
			}
			report += note
		case note != "":
			report += "\n\n" + strings.TrimSpace(note)
		}
	}
	if wt != nil && !settled {
		patch, stat, derr := wt.diff(context.WithoutCancel(ctx))
		switch {
		case derr != nil:
			report += "\n\n[could not collect the subagent's changes: " + derr.Error() + "]"
		case strings.TrimSpace(patch) == "":
			report += "\n\n[the subagent changed nothing in its worktree]"
		default:
			path, perr := savePatch(patch, in.Description)
			report += "\n\n## Changes made in the worktree (not applied)\n" + stat
			if perr == nil {
				report += "\n\nPatch saved to " + path + " — review it, then apply with: git apply " + path
			} else {
				report += "\n\n(could not save the patch to a file: " + perr.Error() + ")"
			}
			report += "\n\n```diff\n" + patch + "\n```"
		}
	}
	return fmt.Sprintf("%s\n\n[subagent %q id=%s%s: %d tool calls, %s, %s in / %s out; continue with task continue=%s]", report, in.Description, childID, t.ranOn(child), countToolUses(child.Messages), time.Since(start).Round(time.Millisecond), tokens(child.Usage.InputTokens+child.Usage.CacheReadTokens), tokens(child.Usage.OutputTokens), childID), nil
}

// DefaultReadOnlyStreamIdle is how long a read-only subagent's model call
// may produce nothing. A reader's call is cheap to make again and its
// parent is waiting, so it gives up sooner than the main agent's 240s.
const DefaultReadOnlyStreamIdle = 120 * time.Second

// readOnlyIdle is the idle bound for read-only subagents: the configured
// ReadOnlyStreamIdle, the default when it is zero, none when negative.
func (t *Task) readOnlyIdle() time.Duration {
	if t.ReadOnlyStreamIdle == 0 {
		return DefaultReadOnlyStreamIdle
	}
	return t.ReadOnlyStreamIdle
}

// partialLabel says, for an error that stopped a subagent mid-job, how to
// introduce what it had found. ok is false for errors that are just
// failures.
func partialLabel(err error) (label string, ok bool) {
	switch {
	case errors.Is(err, ErrMaxIterations):
		return "stopped at the iteration limit", true
	case errors.Is(err, ErrToolLimit):
		return "stopped at the tool-call limit", true
	case errors.Is(err, llm.ErrStreamWatchdog):
		return "stopped because the model stream stalled (" + err.Error() + ")", true
	case errors.Is(err, ErrStuck):
		// Covers ErrReasoningLoop too. No closing call is made for it: a
		// model that was looping would likely loop again.
		return "stopped because it was going in circles (" + err.Error() + ")", true
	}
	return "", false
}

// maxPartialFiles bounds the list of files named in a fallback report.
const maxPartialFiles = 30

// partialFindings is the tool result for a subagent that was stopped. When
// the closing summary call succeeded it is the child's last message and
// is returned as is; otherwise (the call failed, or the stop was a stall
// or a loop, where another call is unlikely to fare better) the child's
// own last assistant texts and the files it looked at stand in for it.
// Text the history merely ends on is never passed off as that summary.
func partialFindings(child *Agent, label string, cause error) string {
	head := "Subagent " + label + "; partial findings:\n\n"
	msgs := child.Messages
	if n := len(msgs); n > 0 && msgs[n-1].Role == llm.RoleAssistant && strings.TrimSpace(msgs[n-1].Text()) != "" && child.closedAt == len(msgs) {
		return head + strings.TrimSpace(msgs[n-1].Text())
	}
	var b strings.Builder
	b.WriteString(head)
	b.WriteString("(no summary could be written; these are its last notes and the files it read)\n")
	texts := recentAssistantTexts(msgs, 3)
	for _, tx := range texts {
		b.WriteString("\n" + tx + "\n")
	}
	if len(texts) == 0 {
		b.WriteString("\n(it had written nothing yet)\n")
	}
	if files := filesTouched(msgs); len(files) > 0 {
		shown := files
		if len(shown) > maxPartialFiles {
			shown = shown[:maxPartialFiles]
		}
		b.WriteString("\nFiles it read: " + strings.Join(shown, ", "))
		if len(files) > len(shown) {
			fmt.Fprintf(&b, " (and %d more)", len(files)-len(shown))
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// childDidWork reports whether a failed child left anything worth handing
// back: an assistant text or a file it read.
func childDidWork(child *Agent) bool {
	return len(recentAssistantTexts(child.Messages, 1)) > 0 || len(filesTouched(child.Messages)) > 0
}

// recentAssistantTexts is the last n non-empty assistant texts, oldest
// first, each cut to a length a parent can afford to read.
func recentAssistantTexts(msgs []llm.Message, n int) []string {
	var out []string
	for i := len(msgs) - 1; i >= 0 && len(out) < n; i-- {
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		if tx := strings.TrimSpace(msgs[i].Text()); tx != "" {
			out = append([]string{textfmt.TruncateTo(tx, 1500)}, out...)
		}
	}
	return out
}

// filesTouched lists, in order and once each, the paths the child's tool
// calls named.
func filesTouched(msgs []llm.Message) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range msgs {
		for _, u := range m.ToolUses() {
			if p := pathArg(u.Input); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// bill charges the parent for what this exchange with the child cost.
// The child's usage is cumulative over its life, so only what is new
// since the last look is added — to the task tool's own total, for
// /agents, and to the parent conversation, so the session total and the
// cost ceiling both see what delegation spent. Called with t.mu held.
func (t *Task) bill(kid *subagent, child *Agent) {
	delta := usageSince(kid.seen, child.Usage)
	kid.seen = child.Usage
	t.usage.Add(delta)
	t.Parent.addSideUsage(child.Settings().Model, delta)
}

// inheritBudget joins the parent's shared account before a child starts.
// Each model call reserves the remainder and charges its usage immediately;
// billing the child's transcript later does not charge that account again.
func (t *Task) inheritBudget(child *Agent) {
	p := t.Parent
	child.Spend = p.Spend
	ceiling := p.MaxCost()
	if ceiling <= 0 {
		return
	}
	child.Prices = p.PriceOf
	account := p.sharedAccount()
	child.budgetMu.Lock()
	child.budget = account
	child.budgetMu.Unlock()
	child.SetMaxCost(ceiling)
}

// briefInput is the one-line summary of a child tool call for the live
// activity readout.
func briefInput(raw string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return textfmt.Clip(textfmt.OneLine(raw), 60)
	}
	for _, k := range []string{"command", "pattern", "path", "url", "description", "query"} {
		if v, ok := m[k].(string); ok {
			return textfmt.Clip(textfmt.OneLine(v), 60)
		}
	}
	return textfmt.Clip(textfmt.OneLine(raw), 60)
}

// usageSince is the usage added between two cumulative snapshots.
func usageSince(before, now llm.Usage) llm.Usage {
	return llm.Usage{
		InputTokens:        now.InputTokens - before.InputTokens,
		OutputTokens:       now.OutputTokens - before.OutputTokens,
		CacheReadTokens:    now.CacheReadTokens - before.CacheReadTokens,
		CacheWriteTokens:   now.CacheWriteTokens - before.CacheWriteTokens,
		CacheWrite1hTokens: now.CacheWrite1hTokens - before.CacheWrite1hTokens,
		ReasoningTokens:    now.ReasoningTokens - before.ReasoningTokens,
		CostUSD:            now.CostUSD - before.CostUSD,
		OffPeak:            now.OffPeak.Sub(before.OffPeak),
	}
}

// runBackground runs prompt on kid in a goroutine that outlives the
// calling tool call, then any messages queued for it (send_subagent_message
// with delivery queue) one turn at a time, and files the report for the
// parent. label is "fork" or "subagent" for the report's first line.
func (t *Task) runBackground(kid *subagent, childID, kind, desc, prompt string, minutes int, label string, start time.Time, emit func(Event)) {
	child := kid.agent
	runCtx := t.bindChildCtx(t.sessionCtx(), kid, minutes)
	t.running.Add(1)
	go func() {
		defer t.running.Done()
		defer t.releaseChild(kid)
		var err error
		for {
			err = child.Run(runCtx, prompt, emit)
			t.Parent.subagentStopHook(childID, kind, child)
			// Before the lock, and before the child can be claimed again.
			// The bill below covers all it has used.
			t.settle(kid, child.UsageSnapshot(), err == nil)
			t.mu.Lock()
			next := ""
			if err == nil && runCtx.Err() == nil && len(kid.queued) > 0 {
				next, kid.queued = kid.queued[0], kid.queued[1:]
				kid.last = "starting a queued message"
			}
			if next == "" {
				t.Parent.Attempts.Finish(kid.attempt, attemptOutcome(err, nil, runCtx), errText(err))
				kid.done = true
				kid.report = bgReport(label, childID+t.ranOn(child), desc, time.Since(start), child, err)
				t.bill(kid, child)
				t.mu.Unlock()
				return
			}
			t.bill(kid, child)
			t.mu.Unlock()
			prompt = next
		}
	}()
}

func bgReport(label, id, desc string, took time.Duration, child *Agent, err error) string {
	head := fmt.Sprintf("%s %q id=%s finished after %s", label, desc, id, took.Round(time.Second))
	switch {
	case errors.Is(err, context.Canceled):
		return head + " (cancelled)"
	case err != nil:
		return head + " with an error: " + err.Error()
	}
	body := strings.TrimSpace(lastAssistantText(child.Messages))
	if body == "" {
		body = "(it finished without a report)"
	}
	return head + "\n" + textfmt.Truncate(body)
}

// FinishedForks returns a note for every background fork that has ended
// since the last call, and never returns the same one twice.
func (t *Task) FinishedForks() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.teamReports
	t.teamReports = nil
	for _, id := range slices.Sorted(maps.Keys(t.children)) {
		kid := t.children[id]
		if kid.report == "" {
			continue
		}
		out = append(out, kid.report)
		kid.report = ""
	}
	return out
}

func lastAssistantText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.RoleAssistant {
			if t := msgs[i].Text(); t != "" {
				return t
			}
		}
	}
	return ""
}

func countToolUses(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.ToolUses())
	}
	return n
}

func tokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// SetRoot moves the project directory editing subagents check out from.
// Children already running keep the worktree they were given — it is a
// checkout of the tree they were asked about — so the count of those is
// reported rather than silently changed under them.
func (t *Task) SetRoot(dir string) (running int) {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Root = dir
	for _, c := range t.children {
		if !c.done {
			running++
		}
	}
	return running
}

// attemptOutcome classifies how a run ended for the attempt store. parent
// is the tool call's context (nil for a background run, which has none).
func attemptOutcome(err error, parent, run context.Context) string {
	switch {
	case err == nil:
		return OutcomeOK
	case parent != nil && parent.Err() != nil, run != nil && run.Err() == context.Canceled:
		return OutcomeCancelled
	case run != nil && run.Err() == context.DeadlineExceeded:
		return OutcomeTimeout
	}
	return OutcomeFailed
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
