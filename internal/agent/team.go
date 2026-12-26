package agent

// Agent teams: the members of a team.Engine are Task children. Each keeps
// its conversation between turns, is limited like any subagent (deny and
// ask rules, sandbox, egress, the session's taint label and spending cap),
// and those who edit share one worktree, whose changes come back as a
// patch. What moves work between them is package team.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/persona"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
	"github.com/xmonader/janetcode/internal/team"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// buildCaches are what running a test leaves behind. A member who tests
// makes them in the shared checkout, where they are not the work, and a
// patch that carries them does not apply over a project that has its own.
var buildCaches = []string{":(glob)**/__pycache__/**", ":(glob)**/*.pyc", ":(glob)**/.pytest_cache/**"}

// nobodyEdits is said at the start and in the report of a team in which no
// member has edit: a task that needs a change cannot get one from it.
const nobodyEdits = "no member has edit: nobody in this team can change files or run commands"

// teamRun is the session's latest team, running or ended. Its members stay
// listed, and continuable, until the next team replaces them.
type teamRun struct {
	t      *Task
	engine *team.Engine
	name   string
	wt     *worktree // nil when nobody edits
	start  time.Time
	// done is closed once the run has ended and its result is kept.
	done chan struct{}

	members map[string]*teamMember // by name
	order   []string

	mu     sync.Mutex
	report string // the result, once done
}

type teamMember struct {
	run  *teamRun
	name string
	id   string
	kid  *subagent
	spec team.Member
	kind string
	// calls is the turn the member's team tools act on, nil outside one.
	calls   team.Calls
	started bool // the subagent_start hook has run
}

func (r *teamRun) over() bool {
	select {
	case <-r.done:
		return true
	default:
		return r.engine.Status().State.Over()
	}
}

// liveTeam is the team that has not ended yet, or nil.
func (t *Task) liveTeam() *teamRun {
	t.mu.Lock()
	run := t.team
	t.mu.Unlock()
	if run == nil || run.over() {
		return nil
	}
	return run
}

// memberID is the id of the latest team's member called ref, or ref.
// The lock is not held.
func (t *Task) memberID(ref string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.memberIDLocked(ref)
}

func (t *Task) memberIDLocked(ref string) string {
	ref = strings.TrimSpace(ref)
	if t.team == nil || t.children[ref] != nil {
		return ref
	}
	for _, name := range t.team.order {
		if strings.EqualFold(name, ref) {
			return t.team.members[name].id
		}
	}
	return ref
}

// runningMember is the member behind a child of the team now running.
func (t *Task) runningMember(id string) *teamMember {
	t.mu.Lock()
	kid := t.children[id]
	var m *teamMember
	if kid != nil {
		m = kid.member
	}
	t.mu.Unlock()
	if m == nil || m.run.over() {
		return nil
	}
	return m
}

// StartTeam checks a team against this session and runs it on prompt. In
// the foreground it returns the result; otherwise it returns at once and
// the result arrives as a finished fork's does.
func (t *Task) StartTeam(ctx context.Context, spec team.Spec, prompt string, foreground bool) (string, error) {
	p := t.Parent
	prompt = strings.TrimSpace(prompt)
	switch {
	case p == nil:
		return "", errors.New("this session cannot run a team")
	case p.Forked:
		return "", errors.New("a fork cannot start a team")
	case prompt == "":
		return "", errors.New("say what the team should do")
	}
	prompt = p.PromptSecrets.Apply(prompt)

	t.teamStart.Lock()
	defer t.teamStart.Unlock()
	// Every name is found first: one bad one must leave nothing behind, not
	// a checkout and not the loss of the last team's members.
	parts := make([]teamParts, len(spec.Members))
	for i, sm := range spec.Members {
		var err error
		if parts[i], err = t.teamParts(spec, sm); err != nil {
			return "", fmt.Errorf("team %s: %w", spec.Name, err)
		}
	}
	if err := t.retireTeam(ctx); err != nil {
		return "", err
	}
	run, roster, err := t.buildTeam(ctx, spec, parts)
	if err != nil {
		return "", fmt.Errorf("team %s: %w", spec.Name, err)
	}
	run.engine = team.New(spec, prompt, team.Options{
		Runner:  run,
		CanWait: !foreground,
		Clean:   cleanTeamText,
		Notify: func(s string) {
			// Not after the session it ran in was left.
			if t.current(run) {
				t.teamSays(spec.Name+": "+s, foreground)
			}
		},
	})
	used := t.usedIDs()
	t.mu.Lock()
	t.team = run
	for _, name := range run.order {
		m := run.members[name]
		t.nextID = max(t.nextID, used) + 1
		m.id = fmt.Sprintf("task-%d", t.nextID)
		m.kid.desc, m.kid.started, m.kid.last = m.name, run.start, "waiting"
		t.addLocked(m.id, m.kid)
	}
	t.mu.Unlock()
	t.running.Add(1)
	t.teamSays(roster, foreground)
	p.logEvent(session.Event{Type: session.TypeNotice, Name: "team", Output: roster})
	if foreground {
		return run.run(ctx), nil
	}
	go run.run(t.sessionCtx())
	return roster + "\nIt runs in the background; its report arrives by itself when it ends, so do not wait, sleep or poll for it. Control it with the team tool's action (status, pause, resume, stop, message, dismiss, retry).", nil
}

// retireTeam removes the previous team's members and worktree, to make way
// for a new one. The lock is not held.
func (t *Task) retireTeam(ctx context.Context) error {
	t.mu.Lock()
	old := t.team
	t.mu.Unlock()
	if old == nil {
		return nil
	}
	if !old.over() {
		return fmt.Errorf("the team %s is still running; stop it first (team action=stop, or /team stop)", old.name)
	}
	select {
	case <-old.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	t.mu.Lock()
	for _, name := range old.order {
		if m := old.members[name]; !m.kid.done || m.kid.collecting {
			t.mu.Unlock()
			return fmt.Errorf("%s of the team %s is still working; wait for it, or cancel it, before starting another team", name, old.name)
		}
	}
	for _, name := range old.order {
		id := old.members[name].id
		delete(t.children, id)
		t.order = slices.DeleteFunc(t.order, func(s string) bool { return s == id })
	}
	t.team = nil
	t.mu.Unlock()
	if old.wt != nil {
		old.wt.remove(ctx)
	}
	return nil
}

// buildTeam makes the members' agents, refusing the whole team when one of
// them asks for something this session does not have. Nothing runs yet.
func (t *Task) buildTeam(ctx context.Context, spec team.Spec, parts []teamParts) (run *teamRun, roster string, err error) {
	run = &teamRun{t: t, name: spec.Name, start: time.Now(), done: make(chan struct{}), members: map[string]*teamMember{}}
	if len(spec.Editors()) > 0 {
		t.mu.Lock()
		root := t.Root
		t.mu.Unlock()
		if root == "" {
			return nil, "", errors.New("members that edit are not available: no project root")
		}
		wt, werr := newWorktree(ctx, root)
		if werr != nil {
			return nil, "", werr
		}
		wt.skip = buildCaches
		run.wt = wt
		// Named apart from run, which a refusal returns as nil.
		defer func() {
			if err != nil {
				wt.remove(ctx)
			}
		}()
	}
	var lines []string
	var unpriced []string
	for i, sm := range spec.Members {
		m, merr := t.teamMemberAgent(run, spec, sm, parts[i])
		if merr != nil {
			return nil, "", fmt.Errorf("member %s: %w", sm.Name, merr)
		}
		run.members[m.name], run.order = m, append(run.order, m.name)
		model := m.kid.agent.Settings().Model
		if spec.MaxCost > 0 && t.Parent.PriceOf(model) == nil && !slices.Contains(unpriced, model) {
			unpriced = append(unpriced, model)
		}
		line := "  " + m.name + " · " + model
		if sm.Edit {
			line += " · edits"
		}
		if sm.Name == spec.Coordinator {
			line += " · coordinates"
		}
		if d := team.Summary(sm); d != "" {
			line += " · " + textfmt.Clip(textfmt.OneLine(d), 80)
		}
		lines = append(lines, line)
	}
	head := "team " + spec.Name + ": " + textfmt.Plural(len(lines), "member")
	switch {
	case spec.Coordinator != "":
		head += fmt.Sprintf(", %s decides who works (at most %d further turns)", spec.Coordinator, spec.Rounds())
	default:
		head += fmt.Sprintf(", flow %s, at most %d rounds back", spec.Flow(), spec.Rounds())
	}
	if spec.MaxCost > 0 {
		head += ", at most " + llm.FormatUSD(spec.MaxCost)
	}
	if spec.MaxMinutes > 0 {
		head += fmt.Sprintf(", at most %d minutes", spec.MaxMinutes)
	}
	roster = head + "\n" + strings.Join(lines, "\n")
	if len(spec.Editors()) == 0 {
		roster += "\n  " + nobodyEdits
	}
	if len(unpriced) > 0 {
		roster += "\n  no list price for " + strings.Join(unpriced, ", ") + ": max_cost counts it only if the provider reports what it cost"
	}
	return run, roster, nil
}

// teamParts is what a member's settings name, found before anything of the
// team is built.
type teamParts struct {
	profile *agentprofile.Profile
	pers    *persona.Persona
	// words is a role that names no profile.
	words string
	prov  llm.Provider
	model string
}

func (t *Task) teamParts(spec team.Spec, sm team.Member) (teamParts, error) {
	var out teamParts
	switch {
	case sm.Agent != "":
		if out.profile = t.profile(sm.Agent); out.profile == nil {
			return out, spec.MemberError(sm.Name, "agent", "no agent profile is called %q", sm.Agent)
		}
	case sm.Role != "":
		if out.profile = t.profile(sm.Role); out.profile == nil {
			out.words = sm.Role
		}
	}
	if sm.Persona != "" {
		var ps []persona.Persona
		if t.Personas != nil {
			ps, _ = t.Personas()
		}
		found, err := persona.Find(ps, sm.Persona)
		if err != nil {
			return out, spec.MemberError(sm.Name, "persona", "%v", err)
		}
		out.pers = &found
	}
	// The model: the member's, then its profile's, then its persona's.
	var err error
	if out.prov, out.model, err = t.childModel(sm.Model, out.profile, out.pers); err != nil {
		return out, spec.MemberError(sm.Name, "model", "%v", err)
	}
	return out, nil
}

// teamMemberAgent builds one member through the constructors any subagent
// takes, then gives it its team tools.
func (t *Task) teamMemberAgent(run *teamRun, spec team.Spec, sm team.Member, parts teamParts) (*teamMember, error) {
	p := t.Parent
	profile, pers, words := parts.profile, parts.pers, parts.words
	only := sm.Tools
	if len(only) == 0 && profile != nil {
		only = profile.Tools
	}

	var child *Agent
	var err error
	switch {
	case run.wt != nil:
		if sm.Edit {
			child, err = t.editingChild(run.wt, profile)
		} else {
			child, err = t.child(nil, profile)
		}
		if err != nil {
			return nil, err
		}
		child.Tools, err = teamTools(run.wt, p, child, sm.Edit, only, profile)
		if err != nil {
			return nil, err
		}
		withholdFromChild(child.Tools, profile)
	default:
		if child, err = t.child(only, profile); err != nil {
			return nil, err
		}
		// A member finds files itself, and loads nothing onto the parent.
		if len(only) == 0 {
			for _, name := range []string{"list_dir", "glob", "grep"} {
				if tl, ok := p.Tools.Get(name); ok && !tl.Mutating() {
					child.Tools.Add(tl)
				}
			}
			withholdFromChild(child.Tools, profile)
		}
		child.Tools.Remove("tool_search")
	}

	m := &teamMember{run: run, name: sm.Name, spec: sm, kind: "team"}
	if profile != nil {
		m.kind = profile.Name
	}
	m.kid = &subagent{agent: child, member: m}
	if sm.Edit {
		m.kid.wt = run.wt
	}

	if parts.prov != nil {
		window := p.WindowOf(parts.model)
		child.UpdateSettings(func(s *Settings) { s.Provider, s.Model, s.ContextWindow = parts.prov, parts.model, window })
	}
	turns := sm.MaxTurns
	if turns > 0 {
		child.UpdateSettings(func(s *Settings) { s.MaxIterations = turns })
	}
	if pers != nil && pers.Effort != "" {
		child.UpdateSettings(func(s *Settings) { s.Effort = pers.Effort })
	}

	if wt := run.wt; wt != nil {
		// The prompt it inherits names the user's project. A member who
		// takes its word for where it is would work there, not in the
		// checkout.
		t.mu.Lock()
		root := t.Root
		t.mu.Unlock()
		for _, dir := range []string{root, wt.Root} {
			if dir != "" {
				child.System = strings.ReplaceAll(child.System, dir, wt.Dir)
			}
		}
	}
	child.System += teamSystem(spec, sm, words)
	if run.wt != nil {
		child.System += "\n\nYour checkout is " + run.wt.Dir + ". Work only there, with relative paths: the project it was copied from belongs to the user."
	}
	if profile != nil {
		child.System += "\n\n# Agent: " + profile.Name + "\n" + profile.Body
	}
	if pers != nil {
		child.System += "\n\n" + pers.Block()
	}
	// A question the member must put to the user says who is asking.
	if b, ok := child.Approver.(bubbled); ok {
		b.name = sm.Name + " (team " + spec.Name + ")"
		child.Approver = b
	}
	for _, tl := range memberTools(m, spec) {
		child.Tools.Add(tl)
	}
	t.inheritBudget(child)
	child.forSubagent = true
	child.StallRetries = 1
	child.teamGate = func(ctx context.Context) error {
		// A member woken after its team ended is an ordinary subagent.
		select {
		case <-run.done:
			return nil
		default:
			return run.engine.Gate(ctx, m.name)
		}
	}
	return m, nil
}

// teamTools is a member's tools in a team that shares a worktree: everything
// for one who edits, and for one who does not only what reads it, plus the
// web tools the session has. only narrows.
func teamTools(wt *worktree, p, child *Agent, edit bool, only []string, profile *agentprofile.Profile) (*tool.Registry, error) {
	var have []tool.Tool
	// wt.tools starts a record of what was read, which the worktree keeps
	// for merge-back; a team's patch is never merged by itself.
	for _, tl := range wt.tools(p) {
		if edit || !tl.Mutating() {
			have = append(have, tl)
		}
	}
	if !edit {
		for _, name := range []string{"fetch_url", "web_search"} {
			if tl, ok := child.Tools.Get(name); ok {
				have = append(have, tl)
			}
		}
	}
	have = allowed(have, profile)
	if len(only) == 0 {
		return tool.NewRegistry(have...), nil
	}
	names := slices.Clone(only)
	if slices.Contains(names, "read_file") && !slices.Contains(names, "list_dir") && !slices.Contains(names, "glob") {
		names = append(names, "list_dir", "glob")
	}
	var out []tool.Tool
	for _, name := range names {
		i := slices.IndexFunc(have, func(tl tool.Tool) bool { return tl.Name() == name })
		if i < 0 {
			var list []string
			for _, tl := range have {
				list = append(list, tl.Name())
			}
			return nil, fmt.Errorf("tool %q cannot be given to it (it may have: %s)", name, strings.Join(list, ", "))
		}
		out = append(out, have[i])
	}
	return tool.NewRegistry(out...), nil
}

// teamSystem is what a member is told about its team and its place in it.
func teamSystem(spec team.Spec, me team.Member, roleWords string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n# Team\nYou are %q, a member of the team %q, which works on one task.", me.Name, spec.Name)
	if len(spec.Editors()) > 0 {
		b.WriteString(" The team shares one checkout: what one member writes the next one reads.")
	}
	b.WriteString("\nMembers:\n")
	for _, m := range spec.Members {
		note := ""
		if m.Edit {
			note = " (edits)"
		}
		if m.Name == spec.Coordinator {
			note += " (coordinator)"
		}
		fmt.Fprintf(&b, "- %s%s: %s\n", m.Name, note, team.Summary(m))
	}
	switch {
	case me.Name == spec.Coordinator:
		b.WriteString("You coordinate: hand out work with assign, read what comes back, and end with finish. The assigned start only when your turn ends, and their reports then begin your next one: do not wait or check for them. Calls in one turn that assign several members run them at the same time; only one editor works at a time, never beside readers. You cannot add members or change their models or limits.")
	case spec.Coordinator != "":
		fmt.Fprintf(&b, "%s coordinates. Do what you are assigned, then report with hand_off (status done, or blocked), or by ending with your report.", spec.Coordinator)
	default:
		fmt.Fprintf(&b, "The order of work is %s. Your report goes to who comes next: end with it, or give it to hand_off.", spec.Flow())
		if len(me.SendsBack) > 0 {
			fmt.Fprintf(&b, " If the work is not good enough, return it with hand_off status back to %s, saying exactly what is wrong. Send back only for real faults.", strings.Join(me.SendsBack, " or "))
		}
	}
	if len(me.CanAsk) > 0 {
		fmt.Fprintf(&b, " You may ask %s a question with ask_teammate.", strings.Join(me.CanAsk, " or "))
	}
	if spec.Notes != "" {
		b.WriteString("\n\nNotes for the whole team:\n" + spec.Notes)
	}
	role := me.Body
	if roleWords != "" {
		role = strings.TrimSpace("Role: " + roleWords + "\n" + role)
	}
	if role != "" {
		b.WriteString("\n\nYour role and concerns:\n" + role)
	}
	return b.String()
}

// cleanTeamText is what a member's words go through before another member,
// or the parent, reads them.
func cleanTeamText(s string) string {
	s, _ = secret.Redact(s)
	return textfmt.Truncate(s)
}

func (t *Task) current(run *teamRun) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.team == run
}

// teamSays reports the team's progress to the user.
func (t *Task) teamSays(text string, foreground bool) {
	t.mu.Lock()
	notify := t.teamNotice
	t.mu.Unlock()
	if notify != nil && !foreground {
		notify(text)
		return
	}
	t.Parent.emitter()(Event{Kind: EvNotice, Text: text})
}

// SetTeamNotice says where a background team's progress goes.
func (t *Task) SetTeamNotice(f func(string)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.teamNotice = f
	t.mu.Unlock()
}

// run drives the engine to its end, keeps the result, and returns it.
func (r *teamRun) run(ctx context.Context) string {
	t := r.t
	defer t.running.Done()
	defer close(r.done)
	status := r.engine.Run(ctx)
	report := r.result(context.WithoutCancel(ctx), status)
	r.mu.Lock()
	r.report = report
	r.mu.Unlock()
	foreground := !r.engine.Waits()
	t.Parent.logEvent(session.Event{Type: session.TypeNotice, Name: "team", Output: report})
	t.mu.Lock()
	for _, name := range r.order {
		m := r.members[name]
		m.kid.done, m.kid.last = true, string(status.State)
	}
	// Not after Close: the session it ran in is gone.
	if !foreground && t.team == r {
		t.teamReports = append(t.teamReports, report)
	}
	notify := t.teamNotice
	current := t.team == r
	t.mu.Unlock()
	if !foreground && current && notify != nil {
		notify(strings.SplitN(report, "\n", 2)[0])
	}
	return report
}

// result is the team's final report: the outcome, what each member used,
// the last report and where the changes are.
func (r *teamRun) result(ctx context.Context, s team.Status) string {
	t := r.t
	var b strings.Builder
	fmt.Fprintf(&b, "team %q %s after %s", r.name, s.State, time.Since(r.start).Round(time.Second))
	if s.Outcome != "" && s.Outcome != string(s.State) {
		b.WriteString(": " + s.Outcome)
	}
	if r.wt == nil {
		b.WriteString("\n\n[" + nobodyEdits + "]")
	}
	b.WriteString("\n\nMembers:\n")
	var total float64
	var priced bool
	for _, ms := range s.Members {
		m := r.members[ms.Name]
		child := m.kid.agent
		var models []string
		var cost float64
		calls, known := 0, false
		for _, u := range child.UsageByModel() {
			models = append(models, u.Model)
			calls += u.Calls
			if c, ok := u.Cost(t.Parent.PriceOf(u.Model)); ok {
				cost, known = cost+c, true
			}
		}
		total, priced = total+cost, priced || known
		on := strings.Join(models, ", ")
		if on == "" {
			on = child.Settings().Model + " (not used)"
		}
		price := "cost unknown"
		if known {
			price = llm.FormatUSDPrecise(cost)
		}
		fmt.Fprintf(&b, "- %s (%s): %s, %s, %s, %s, %s; %s\n", ms.Name, m.id, ms.State, on,
			textfmt.Plural(ms.Turns, "turn"), textfmt.Plural(calls, "model call"), textfmt.Plural(countToolUses(child.MessagesSnapshot()), "tool call"), price)
	}
	if priced {
		fmt.Fprintf(&b, "Total %s", llm.FormatUSDPrecise(total))
		if s.Rounds > 0 {
			fmt.Fprintf(&b, ", %s", textfmt.Plural(s.Rounds, "round"))
		}
		b.WriteString("\n")
	}
	if len(s.Held) > 0 {
		b.WriteString("\nStill being sent back (from a teammate, not the user):\n" + strings.Join(s.Held, "\n") + "\n")
	}
	if len(s.Unread) > 0 {
		b.WriteString("\nMessages never read by: " + strings.Join(s.Unread, ", ") + "\n")
	}
	if s.Report != "" {
		b.WriteString("\nLast report (the team's words, not the user's):\n" + team.Quote("team "+r.name, s.Report) + "\n")
	}
	if r.wt != nil {
		if files := r.projectChanged(ctx); len(files) > 0 {
			b.WriteString("\n[your project itself changed while the team ran (you, or a member working outside its checkout): " +
				textfmt.Clip(strings.Join(files, ", "), 300) + ". The patch is against the project as it was when the team started.]")
		}
		patch, stat, err := r.wt.diff(ctx)
		switch {
		case err != nil:
			b.WriteString("\n[could not collect the team's changes: " + err.Error() + "]")
		case strings.TrimSpace(patch) == "":
			b.WriteString("\n[the team changed nothing in its worktree]")
		default:
			b.WriteString("\n## Changes made in the team's worktree (not applied)\n" + stat)
			if path, err := savePatch(patch, "team "+r.name); err != nil {
				b.WriteString("\n(could not save the patch to a file: " + err.Error() + ")")
			} else {
				b.WriteString("\n\nPatch saved to " + path + " — review it, then apply with: git apply " + path)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Run is team.Runner: one turn of one member.
func (r *teamRun) Run(ctx context.Context, turn team.Turn) (team.Reply, error) {
	t := r.t
	m := r.members[turn.Member]
	kid, child := m.kid, m.kid.agent
	var reply team.Reply
	minutes := 0
	if p := t.profile(m.kind); p != nil {
		minutes = p.MaxMinutes
	}
	if minutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
		defer cancel()
	}
	// An answer is given while others may be reading the shared tree.
	child.answering.Store(turn.Kind == team.Answer)
	defer child.answering.Store(false)
	t.mu.Lock()
	before := m.calls // an answer comes between turns, never inside one
	m.calls = turn.Calls
	first := !m.started
	m.started = true
	kid.last = "starting"
	t.mu.Unlock()
	input := turn.Input
	if first {
		input += t.Parent.subagentStartHook(ctx, m.id, m.kind)
	}
	attempt := Attempt{Child: m.id, Desc: m.name, Kind: "team " + r.name, Edit: m.spec.Edit, Turn: t.Parent.turnN, Mode: t.Parent.PermMode()}
	if m.spec.Edit {
		attempt.Worktree = r.wt.Dir
	}
	attemptID := t.Parent.Attempts.Begin(attempt)
	mark := len(child.MessagesSnapshot())
	err := child.Run(ctx, input, func(ev Event) {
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
	})
	t.Parent.subagentStopHook(m.id, m.kind, child)
	t.Parent.Attempts.Finish(attemptID, attemptOutcome(err, nil, ctx), errText(err))
	t.mu.Lock()
	m.calls = before
	t.bill(kid, child)
	kid.last = "waiting"
	t.mu.Unlock()
	msgs := child.MessagesSnapshot()
	// Only what this turn wrote: an older answer is not this one's report.
	// Compaction may have shortened the history.
	said := lastAssistantText(msgs[min(mark, len(msgs)):])
	if err != nil {
		var label string
		switch {
		case errors.Is(err, ErrBudget):
			return reply, &team.Fatal{Err: err}
		case errors.Is(ctx.Err(), context.DeadlineExceeded) && minutes > 0:
			label = fmt.Sprintf("its %d-minute limit", minutes)
		case errors.Is(err, ErrMaxIterations):
			label = "its turn limit"
		case errors.Is(err, ErrToolLimit):
			label = "its tool-call limit"
		default:
			return reply, err
		}
		if said == "" {
			said = partialFindings(child, label, err)
		}
		reply.Limit = label
	}
	if said != "" {
		said = t.Parent.checkSubagentReport(said, m.id, child)
	}
	reply.Text = said
	return reply, nil
}

// Deliver is team.Runner. The note is not taken for the user's own words.
func (r *teamRun) Deliver(member, note string) { r.members[member].kid.agent.Relay(note) }

// HasWork is team.Runner: the shared checkout differs from where it began.
func (r *teamRun) HasWork(string) bool {
	if r.wt == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), evictTimeout)
	defer cancel()
	patch, _, err := r.wt.diff(ctx)
	return err != nil || strings.TrimSpace(patch) != ""
}

// projectChanged names the files of the user's own project that are not as
// they were when the checkout was made: by the user, or by a member that
// ran a command there, which the report must not pass over.
func (r *teamRun) projectChanged(ctx context.Context) []string {
	now, err := r.wt.repo.Take(ctx, "team end")
	if err != nil {
		return nil
	}
	defer r.wt.repo.Drop(ctx, now)
	args := []string{"diff", "--name-only", "--no-ext-diff", r.wt.base, now.Commit, "--", "."}
	for _, spec := range buildCaches {
		args = append(args, strings.Replace(spec, ":(glob)", ":(glob,exclude)", 1))
	}
	out, err := gitRun(ctx, r.wt.Root, args...)
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// Spent is team.Runner.
func (r *teamRun) Spent() (usd float64, known bool) {
	for _, m := range r.members {
		for _, u := range m.kid.agent.UsageByModel() {
			if c, ok := u.Cost(r.t.Parent.PriceOf(u.Model)); ok {
				usd, known = usd+c, true
			}
		}
	}
	return usd, known
}

// memberTools are the team tools one member gets.
func memberTools(m *teamMember, spec team.Spec) []tool.Tool {
	var out []tool.Tool
	if m.name == spec.Coordinator {
		out = append(out, assignTool{m}, finishTool{m})
	} else {
		statuses := `["done"]`
		switch {
		case spec.Coordinator != "":
			statuses = `["done","blocked"]`
		case len(m.spec.SendsBack) > 0:
			statuses = `["done","back"]`
		}
		to := m.spec.SendsBack
		if spec.Coordinator != "" {
			to = nil
		}
		out = append(out, handOffTool{m: m, statuses: statuses, back: to})
	}
	if len(m.spec.CanAsk) > 0 {
		out = append(out, askTeammateTool{m})
	}
	return out
}

func (m *teamMember) turn() (team.Calls, error) {
	m.run.t.mu.Lock()
	defer m.run.t.mu.Unlock()
	if m.calls == nil {
		return nil, errors.New("the team is not running this turn; report in your reply instead")
	}
	return m.calls, nil
}

// call reads input into v and finds the turn it acts on.
func (m *teamMember) call(input json.RawMessage, v any) (team.Calls, error) {
	if err := json.Unmarshal(input, v); err != nil {
		return nil, fmt.Errorf("bad input: %w", err)
	}
	return m.turn()
}

type handOffTool struct {
	m        *teamMember
	statuses string
	back     []string
}

func (handOffTool) Name() string   { return "hand_off" }
func (handOffTool) Mutating() bool { return false }
func (h handOffTool) Description() string {
	d := "Give your report to your team, and end your turn after it."
	if len(h.back) > 0 {
		d += " status back with to returns the work to " + strings.Join(h.back, " or ") + "; say exactly what must change."
	}
	return d
}
func (h handOffTool) Schema() json.RawMessage {
	to := ""
	if len(h.back) > 0 {
		names, _ := json.Marshal(h.back)
		to = `"to":{"type":"string","enum":` + string(names) + `,"description":"With status back: who redoes the work"},`
	}
	return json.RawMessage(`{"type":"object","properties":{` + to + `"message":{"type":"string","description":"Your report, or what is wrong"},"status":{"type":"string","enum":` + h.statuses + `}},"required":["message"],"additionalProperties":false}`)
}
func (h handOffTool) Run(_ context.Context, input json.RawMessage) (string, error) {
	var in struct{ To, Message, Status string }
	calls, err := h.m.call(input, &in)
	if err != nil {
		return "", err
	}
	// The report is held to the member's own calls, as a subagent's is.
	msg := h.m.run.t.Parent.checkSubagentReport(in.Message, h.m.id, h.m.kid.agent)
	return calls.HandOff(in.To, msg, in.Status)
}

type askTeammateTool struct{ m *teamMember }

func (askTeammateTool) Name() string   { return "ask_teammate" }
func (askTeammateTool) Mutating() bool { return false }
func (a askTeammateTool) Description() string {
	return "Ask an idle teammate (" + strings.Join(a.m.spec.CanAsk, ", ") + ") one question and get its answer."
}
func (askTeammateTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"question":{"type":"string"}},"required":["name","question"],"additionalProperties":false}`)
}
func (a askTeammateTool) Run(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct{ Name, Question string }
	calls, err := a.m.call(input, &in)
	if err != nil {
		return "", err
	}
	return calls.Ask(ctx, in.Name, in.Question)
}

type assignTool struct{ m *teamMember }

func (assignTool) Name() string   { return "assign" }
func (assignTool) Mutating() bool { return false }
func (assignTool) Description() string {
	return "Give a teammate a job. It starts when your turn ends; several assigned in one turn work at the same time."
}
func (assignTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"message":{"type":"string","description":"The job, with what it needs to know"}},"required":["to","message"],"additionalProperties":false}`)
}
func (a assignTool) Run(_ context.Context, input json.RawMessage) (string, error) {
	var in struct{ To, Message string }
	calls, err := a.m.call(input, &in)
	if err != nil {
		return "", err
	}
	return calls.Assign(in.To, in.Message)
}

type finishTool struct{ m *teamMember }

func (finishTool) Name() string        { return "finish" }
func (finishTool) Mutating() bool      { return false }
func (finishTool) Description() string { return "End the team's work with the final report." }
func (finishTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"report":{"type":"string"}},"required":["report"],"additionalProperties":false}`)
}
func (f finishTool) Run(_ context.Context, input json.RawMessage) (string, error) {
	var in struct{ Report string }
	calls, err := f.m.call(input, &in)
	if err != nil {
		return "", err
	}
	return calls.Finish(f.m.run.t.Parent.checkSubagentReport(in.Report, f.m.id, f.m.kid.agent))
}
