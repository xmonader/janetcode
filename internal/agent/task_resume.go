package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/fsutil"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/persona"
	"github.com/xmonader/janetcode/internal/session"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
)

// A read-only subagent's conversation is saved after every step, so that
// one cut off by janetcode exiting or crashing can be continued when the
// session is resumed. The file is removed once the subagent finishes, so
// only unfinished ones are left. Editing subagents and forks are not
// saved: their work is tied to a checkout or to the session's own tree.

const savedVersion = 1

// The bounds on what one session keeps. Over the size, the last copy that
// fitted stays; over the number, the oldest goes.
var (
	maxSavedBytes = 8 << 20
	maxSavedFiles = 16
)

// savedChild is one subagent as its file holds it. Messages are the
// child's own history, so tool output in it is already redacted.
type savedChild struct {
	Version     int      `json:"version"`
	Session     string   `json:"session"`
	ID          string   `json:"id"`
	Description string   `json:"description,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Agent       string   `json:"agent,omitempty"`
	Persona     string   `json:"persona,omitempty"`
	Tools       []string `json:"tools"`
	Model       string   `json:"model"`
	Effort      string   `json:"effort,omitempty"`
	// Brief is the job it was first given. Call and Prompt are the id of
	// the task call that last ran it and the prompt that call gave, which
	// is how recovery knows whose an interrupted call was.
	Brief  string `json:"brief"`
	Call   string `json:"call,omitempty"`
	Prompt string `json:"prompt"`
	// Usage is cumulative over the child's life; Billed is the part of it
	// the session has already been charged.
	Usage    llm.Usage     `json:"usage"`
	Billed   llm.Usage     `json:"billed"`
	Saved    time.Time     `json:"saved"`
	Messages []llm.Message `json:"messages"`

	path string
}

var taskID = regexp.MustCompile(`^task-([0-9]+)$`)

// sessionFile is the file and id of the session the agent writes to, or
// empty strings when it keeps none.
func (a *Agent) sessionFile() (path, id string) {
	a.logState.mu.Lock()
	log := a.Log
	a.logState.mu.Unlock()
	if s, ok := log.(*session.Session); ok && s != nil {
		return s.Path(), s.Meta.ID
	}
	return "", ""
}

// usedIDs is the highest task number this session has on disk, in a saved
// conversation or an attempt, so a restart does not hand one out again.
func (t *Task) usedIDs() int {
	path, _ := t.Parent.sessionFile()
	var ids []string
	if path != "" {
		prefix := strings.TrimSuffix(session.SubagentPath(path, ""), ".json")
		for _, f := range session.SubagentPaths(path) {
			ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(f, prefix), ".json"))
		}
	}
	for _, a := range t.Parent.Attempts.All() {
		ids = append(ids, a.Child)
	}
	high := 0
	for _, id := range ids {
		if m := taskID.FindStringSubmatch(id); m != nil {
			n, _ := strconv.Atoi(m[1])
			high = max(high, n)
		}
	}
	return high
}

// newSaved is the record for a new read-only child, or nil when there is
// no session to keep it beside. The path is fixed here: a child that ends
// after the parent has moved to another session still writes to its own.
func (t *Task) newSaved(id, desc, kind string, profile *agentprofile.Profile, pers *persona.Persona) *savedChild {
	path, sid := t.Parent.sessionFile()
	if path == "" {
		return nil
	}
	s := &savedChild{Version: savedVersion, Session: sid, ID: id, Description: desc, Kind: kind, path: session.SubagentPath(path, id)}
	if profile != nil {
		s.Agent = profile.Name
	}
	if pers != nil {
		s.Persona = pers.Name
	}
	return s
}

// saveSteps has kid saved between its steps.
func (t *Task) saveSteps(kid *subagent) {
	if kid.saved == nil {
		return
	}
	kid.agent.saveStep = func() {
		t.mu.Lock()
		billed := kid.seen
		t.mu.Unlock()
		t.save(kid, billed)
	}
}

// save writes kid's file. A failure is said once and otherwise ignored:
// the subagent's work does not depend on it. Not to be called under t.mu:
// the notice reaches a front-end that may ask for the children.
func (t *Task) save(kid *subagent, billed llm.Usage) error {
	s := kid.saved
	child := kid.agent
	set := child.Settings()
	s.Tools = child.Tools.Names()
	s.Model, s.Effort = set.Model, set.Effort
	s.Usage, s.Billed = child.UsageSnapshot(), billed
	s.Saved = time.Now()
	s.Messages = child.MessagesSnapshot()
	data, err := json.Marshal(s)
	if err == nil && len(data) > maxSavedBytes {
		err = fmt.Errorf("it is over %d MiB", maxSavedBytes>>20)
	}
	if err == nil {
		_, statErr := os.Stat(s.path)
		err = fsutil.AtomicWriteMode(s.path, data, fsutil.PrivateFileMode)
		if err == nil && errors.Is(statErr, fs.ErrNotExist) {
			t.dropOldest(s.path)
		}
	}
	if err != nil && t.saveFailed.CompareAndSwap(false, true) {
		t.Parent.emitter()(Event{Kind: EvNotice, Text: fmt.Sprintf("could not save subagent %s for resuming: %v", s.ID, err)})
	}
	return err
}

// dropOldest removes the oldest saved files over the bound, keeping keep.
func (t *Task) dropOldest(keep string) {
	path, _ := t.Parent.sessionFile()
	if path == "" {
		return
	}
	files := session.SubagentPaths(path)
	age := map[string]time.Time{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			age[f] = st.ModTime()
		}
	}
	slices.SortFunc(files, func(a, b string) int { return age[a].Compare(age[b]) })
	over := len(files) - maxSavedFiles
	for _, f := range files {
		if over <= 0 {
			return
		}
		if f != keep {
			_ = os.Remove(f)
			over--
		}
	}
}

// settle ends a run: a subagent that finished needs no file, any other
// keeps its conversation as it now stands.
func (t *Task) settle(kid *subagent, billed llm.Usage, finished bool) {
	if kid.saved == nil {
		return
	}
	if finished {
		_ = os.Remove(kid.saved.path)
		return
	}
	// An older copy says less was billed than now has been: continuing
	// from it would charge that again.
	if t.save(kid, billed) != nil {
		_ = os.Remove(kid.saved.path)
	}
}

// loadSaved reads the saved subagent id of this session. A missing one is
// fs.ErrNotExist.
func (t *Task) loadSaved(id string) (*savedChild, error) {
	path, sid := t.Parent.sessionFile()
	if path == "" || !taskID.MatchString(id) {
		return nil, fs.ErrNotExist
	}
	file := session.SubagentPath(path, id)
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, err
	}
	if head.Version != savedVersion {
		return nil, fmt.Errorf("unknown format version %d", head.Version)
	}
	s := &savedChild{path: file}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if s.Session != sid || s.ID != id {
		return nil, fs.ErrNotExist
	}
	if len(s.Messages) == 0 || len(s.Tools) == 0 {
		return nil, errors.New("it holds no conversation")
	}
	s.Messages = closeOpenCalls(s.Messages)
	return s, nil
}

// restore rebuilds a saved subagent through the constructor a new one
// takes, so it has no tool or permission a new one would not get now. A
// nil subagent and nil error mean nothing was saved under id. note says
// what differs from the one that was saved.
func (t *Task) restore(id string) (kid *subagent, note string, err error) {
	s, err := t.loadSaved(id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	fail := func(err error) (*subagent, string, error) {
		return nil, "", fmt.Errorf("cannot continue subagent %s: %w; start a new one", id, err)
	}
	if err != nil {
		return fail(fmt.Errorf("its saved conversation could not be read (%w)", err))
	}
	var profile *agentprofile.Profile
	if s.Agent != "" {
		if profile = t.profile(s.Agent); profile == nil {
			return fail(fmt.Errorf("the %q agent it ran as no longer exists", s.Agent))
		}
	}
	var pers *persona.Persona
	if s.Persona != "" {
		var ps []persona.Persona
		if t.Personas != nil {
			ps, _ = t.Personas()
		}
		p, perr := persona.Find(ps, s.Persona)
		if perr != nil {
			return fail(perr)
		}
		pers = &p
	}
	var names, gone []string
	for _, name := range s.Tools {
		tl, ok := t.Parent.Tools.Get(name)
		switch {
		case !ok || tl.Mutating() || name == t.Name() || parentOnlyTool(tl),
			profile != nil && len(profile.Tools) > 0 && !slices.Contains(profile.Tools, name):
			gone = append(gone, name)
		default:
			names = append(names, name)
		}
	}
	// An empty list would mean every read-only tool.
	if len(names) == 0 {
		return fail(errors.New("none of its tools is available now"))
	}
	child, err := t.child(names, profile)
	if err != nil {
		return fail(err)
	}
	if slices.Contains(s.Tools, searchTool) {
		t.offerSearch(child, profile)
	}
	if profile != nil {
		child.System += "\n\n# Agent: " + profile.Name + "\n" + profile.Body
	}
	if pers != nil {
		child.System += "\n\n" + pers.Block()
	}
	var notes []string
	cur := child.Settings()
	model, prov, ok := s.Model, cur.Provider, s.Model == cur.Model
	// The saved id is one that ran; the config's own routing takes it
	// when the lists that found it the first time are not to be had.
	for _, route := range []func(string) (llm.Provider, string, error){t.Models, t.Parent.Route} {
		if ok || route == nil {
			continue
		}
		if p, resolved, err := route(s.Model); err == nil && (p != nil || resolved != "") {
			prov, model, ok = cmp.Or(p, prov), cmp.Or(resolved, s.Model), true
		}
	}
	if !ok {
		model = cur.Model
		notes = append(notes, fmt.Sprintf("its model %s is not available, so it runs on %s", s.Model, model))
	}
	window := t.Parent.WindowOf(model)
	child.UpdateSettings(func(set *Settings) {
		set.Provider, set.Model, set.ContextWindow, set.Effort = prov, model, window, s.Effort
	})
	if len(gone) > 0 {
		notes = append(notes, "no longer has: "+strings.Join(gone, ", "))
	}
	child.setMessages(s.Messages)
	// What it had read is in its context again.
	if !t.Parent.Off["taint"] {
		labelHistory(t.Parent.taintTracker(), s.Messages)
	}
	child.usageMu.Lock()
	child.Usage = s.Usage
	child.usageMu.Unlock()
	if len(notes) > 0 {
		note = "resumed subagent " + id + ": " + strings.Join(notes, "; ")
	}
	return &subagent{agent: child, saved: s, seen: s.Billed, desc: s.Description, done: true}, note, nil
}

// billRestored charges the session for what a restored child had spent and
// not yet billed. The calls were made by another process, so a --max-cost
// account already open here has not counted them either.
func (t *Task) billRestored(kid *subagent) {
	p := t.Parent
	p.budgetMu.Lock()
	account := p.budget
	p.budgetMu.Unlock()
	t.mu.Lock()
	delta := usageSince(kid.seen, kid.agent.UsageSnapshot())
	t.bill(kid, kid.agent)
	t.mu.Unlock()
	if account == nil {
		return
	}
	if cost, ok := delta.CallCost(p.PriceOf(kid.agent.Settings().Model)); ok {
		account.mu.Lock()
		account.spent += cost
		account.known = true
		account.mu.Unlock()
	}
}

// noSubagent is the error for continuing an id that is neither running
// nor saved.
func (t *Task) noSubagent(id string) error {
	for _, a := range slices.Backward(t.Parent.Attempts.All()) {
		if a.Child != id {
			continue
		}
		switch {
		case a.Edit:
			return fmt.Errorf("subagent %s was an editing subagent and cannot be continued; start a new one", id)
		case a.Fork:
			return fmt.Errorf("subagent %s was a fork and cannot be continued; start a new one", id)
		}
		break
	}
	return fmt.Errorf("no subagent %q (it may have been retired; start a new one)", id)
}

type callIDKey struct{}

// withCallID gives a tool call's context the call's id.
func withCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callIDKey{}, id)
}

// noteCall records on the saved child which call is running it, and with
// what prompt. A recovery carrying that same call on leaves the prompt the
// call itself gave, so a second crash finds it too.
func (s *savedChild) noteCall(ctx context.Context, prompt string) {
	if s == nil {
		return
	}
	if id, _ := ctx.Value(callIDKey{}).(string); id != s.Call {
		s.Call, s.Prompt = id, prompt
	}
}

const interruptedPrompt = "You were interrupted: janetcode stopped while you were working. Carry on with your original job and report."

// continuation is for recovery: the input that continues the subagent an
// interrupted task call was running, in place of running the call again.
// ok is false unless exactly one saved conversation is that call's and it
// can be rebuilt.
func (t *Task) continuation(c session.PendingCall) (input json.RawMessage, id string, ok bool) {
	var in TaskInput
	if json.Unmarshal(c.Input, &in) != nil || in.Fork || in.Edit || in.Cancel != "" || in.Steer != "" {
		return nil, "", false
	}
	path, _ := t.Parent.sessionFile()
	if path == "" {
		return nil, "", false
	}
	var found []*savedChild
	prefix := strings.TrimSuffix(session.SubagentPath(path, ""), ".json")
	for _, f := range session.SubagentPaths(path) {
		s, err := t.loadSaved(strings.TrimSuffix(strings.TrimPrefix(f, prefix), ".json"))
		if err != nil || s.Call != c.ID {
			continue
		}
		// A server may hand out an id again, so the call has to ask for
		// this one too.
		if in.Continue == s.ID || (in.Continue == "" && in.Prompt == s.Prompt) {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		return nil, "", false
	}
	s := found[0]
	if kid, _, err := t.restore(s.ID); err != nil || kid == nil {
		return nil, "", false
	}
	prompt := interruptedPrompt
	// Compaction may have taken the job out of its history.
	if !strings.Contains(s.Messages[0].Text(), s.Brief) {
		prompt += "\n\nYour original job was:\n" + s.Brief
	}
	input, err := json.Marshal(TaskInput{Description: in.Description, Prompt: prompt, Continue: s.ID})
	if err != nil {
		return nil, "", false
	}
	return input, s.ID, true
}

// resumeHint ends an orphaned attempt's line in OrphanNotice.
func (a *Agent) resumeHint(at Attempt) string {
	switch {
	case at.Edit:
		return " (an editing subagent: it cannot be continued)"
	case at.Fork:
		return " (a fork: it cannot be continued)"
	}
	if a.recovering[at.Child] {
		return " (it is being continued now: its report is the result of that task call)"
	}
	if t := a.TaskTool(); t != nil {
		if _, err := t.loadSaved(at.Child); err == nil {
			return " (continue it with task continue=" + at.Child + ")"
		}
	}
	return " (nothing was saved of it: it cannot be continued)"
}

func (t *Task) profile(name string) *agentprofile.Profile {
	for _, p := range t.profiles() {
		if strings.EqualFold(p.Name, name) {
			return &p
		}
	}
	return nil
}
