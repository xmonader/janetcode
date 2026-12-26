package agent

// The team tool and /team: the ways into agent teams (team.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/xmonader/janetcode/internal/cmdresult"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/team"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// TeamTool runs and controls an agent team. It is deferred, so that a
// session that never asks for a team pays only its name, and it stays on
// the parent session.
type TeamTool struct{ Task *Task }

func (*TeamTool) Name() string     { return "team" }
func (*TeamTool) Mutating() bool   { return false }
func (*TeamTool) ParentOnly() bool { return true }
func (*TeamTool) Description() string {
	return "Run a team of named agents on one task, each with its own role, concerns and optionally model, handing work to each other: give task with team (a saved one) or members. Or control the team that is running with action. Use it when the user asks for a team or for agents working together, not otherwise. It runs in the background and its report arrives when it ends; members who edit share one git worktree and the changes come back as a patch to review and apply. To start one give task and members (or team) and leave action, member and text out."
}
func (*TeamTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{
"task":{"type":"string","description":"Required to start: what the team is to do, with what it needs to know"},
"team":{"type":"string","description":"Name of a saved team, instead of members"},
"members":{"type":"array","description":"At most 8","items":{"type":"object","properties":{
"name":{"type":"string"},
"does":{"type":"string","description":"Its role and concerns"},
"model":{"type":"string","description":"Optional: only when the user names one, in their words; never guess an id"},
"agent":{"type":"string","description":"Optional: an agent profile, only if the user names one"},
"persona":{"type":"string","description":"Optional: a saved persona, only if the user names one"},
"edit":{"type":"boolean","description":"Needed to change files or run any command, tests included"},
"sends_back_to":{"type":"array","items":{"type":"string"},"description":"For a reviewer or tester: earlier members it may return faulty work to. Not who it hands on to, which is the flow"},
"can_ask":{"type":"array","items":{"type":"string"},"description":"Members it may ask a question"}},
"required":["name","does"],"additionalProperties":false}},
"flow":{"type":"string","description":"e.g. \"ada -> rex & uma -> ada\": steps joined by ->, & works at the same time; an editor needs a step of its own. Names only: do not spell out send-backs. Default: members in order"},
"coordinator":{"type":"string","description":"Set when the user says somebody coordinates or leads: that name, listed in members too. It assigns the work, so leave flow out"},
"max_rounds":{"type":"integer","description":"Times work may be sent back (default 3)"},
"action":{"type":"string","enum":["status","pause","resume","stop","message","dismiss","retry"]},
"member":{"type":"string","description":"For message, dismiss and retry"},
"text":{"type":"string","description":"For message only; the job to start goes in task"}},
"additionalProperties":false}`)
}

type teamInput struct {
	Task        string            `json:"task"`
	Team        string            `json:"team"`
	Members     []team.ToolMember `json:"members"`
	Flow        string            `json:"flow"`
	Coordinator string            `json:"coordinator"`
	MaxRounds   int               `json:"max_rounds"`
	Action      string            `json:"action"`
	Member      string            `json:"member"`
	Text        string            `json:"text"`
}

func (tt *TeamTool) Run(ctx context.Context, input json.RawMessage) (string, error) {
	t := tt.Task
	if t == nil || t.Parent == nil {
		return "", errors.New("this session cannot run a team")
	}
	if t.Parent.Forked {
		return "", errors.New("a fork cannot run a team")
	}
	var in teamInput
	// Models send the members as a string holding the JSON.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(input, &raw); err != nil {
		return "", fmt.Errorf("bad input: %w", err)
	}
	if m, ok := raw["members"]; ok && len(m) > 0 && m[0] == '"' {
		var s string
		if json.Unmarshal(m, &s) == nil {
			raw["members"] = json.RawMessage(s)
		}
		input, _ = json.Marshal(raw)
	}
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return "", fmt.Errorf("bad input: %w", err)
	}
	starts := len(in.Members) > 0 || in.Team != ""
	// The user's own request is the job of a team they asked for, when the
	// call that starts it says none.
	said := t.Parent.askedForTeam()
	if starts && t.liveTeam() == nil && strings.TrimSpace(in.Task+in.Text) == "" {
		in.Task = said
	}
	// A model filling in every field sends an action along with a team to
	// start; with none running there is nothing for it to act on.
	if in.Action != "" && starts && t.liveTeam() == nil {
		if strings.TrimSpace(in.Task+in.Text) == "" {
			return "", fmt.Errorf(`no team is running, so there is nothing to %s. To start this one, give "task" (what it should do) and leave "action" out`, in.Action)
		}
		in.Action, in.Member = "", ""
	}
	if in.Action != "" {
		if len(in.Members) > 0 || in.Task != "" {
			return "", errors.New(`a team is running: give "action" alone to control it, or stop it before starting another`)
		}
		return t.TeamAction(in.Action, in.Member, in.Text, false, false)
	}
	var spec team.Spec
	var err error
	if name := testerWithoutEdit(input); name != "" {
		return "", fmt.Errorf(`%s is to run tests, and only a member with "edit":true can run a command: send the whole call again with it, or with "edit":false if it only reads`, name)
	}
	if starts && strings.TrimSpace(in.Task+in.Text) == "" {
		return "", errors.New(`say what the team should do in "task", and send the whole call again with it`)
	}
	// A member described as coordinating is the coordinator, whether or not
	// the call says so in its own field; the flow is then its to decide.
	if in.Coordinator == "" {
		for _, m := range in.Members {
			if coordinates.MatchString(m.Does) {
				in.Coordinator, in.Flow = m.Name, ""
				break
			}
		}
	}
	// A model filling in every field gives the task as the text.
	if strings.TrimSpace(in.Task) == "" {
		in.Task = in.Text
	}
	switch {
	case in.Team != "" && len(in.Members) > 0:
		return "", errors.New("give team or members, not both")
	case in.Team != "":
		if spec, err = t.SavedTeam(in.Team); err != nil {
			return "", err
		}
		if in.Flow != "" && strings.Join(strings.Fields(in.Flow), " ") != spec.Flow() ||
			in.Coordinator != "" && !strings.EqualFold(in.Coordinator, spec.Coordinator) {
			return "", fmt.Errorf(`the saved team %s has its own flow (%s): leave "flow" and "coordinator" out`, spec.Name, spec.Flow())
		}
		// Fewer rounds than the file allows may be asked for, not more.
		if in.MaxRounds > 0 && in.MaxRounds < spec.Rounds() {
			spec.MaxRounds = in.MaxRounds
		}
	case len(in.Members) > 0:
		inline := team.Inline{Members: in.Members, Flow: in.Flow, Coordinator: in.Coordinator, MaxRounds: in.MaxRounds}
		if spec, err = inline.Build("adhoc"); err != nil {
			return "", err
		}
		t.mu.Lock()
		t.adhoc = &spec
		t.mu.Unlock()
	default:
		return "", errors.New(`"members" is missing: this call lists nobody. Send it again with "task" and a "members" list, one entry for each name, such as [{"name":"ada","does":"writes the fix","edit":true},{"name":"rex","does":"reviews it","sends_back_to":["ada"]}], or "team" for a saved one`)
	}
	return t.StartTeam(ctx, spec, in.Task, t.TeamForeground)
}

// coordinates matches a member described as the one who hands out the work.
var coordinates = regexp.MustCompile(`(?i)^\s*(?:the |a |team )?(?:coordinat|leads? the team)`)

// runsTests matches a role that needs a shell, and notRuns the same words
// refusing one.
var (
	runsTests = regexp.MustCompile(`(?i)\b(?:run|runs|running|execute|executes)\b[^.;,]{0,30}\b(?:tests?|pytest|test suite|build)\b`)
	notRuns   = regexp.MustCompile(`(?i)\b(?:not|never|no|without|don't|doesn't)\b[^.;,]{0,20}\b(?:run|runs|running|execute|executes)\b`)
)

// testerWithoutEdit is the first described member that is to run tests and
// says nothing about edit, which it cannot do without.
func testerWithoutEdit(input json.RawMessage) string {
	var in struct {
		Members []struct {
			Name string `json:"name"`
			Does string `json:"does"`
			Edit *bool  `json:"edit"`
		} `json:"members"`
	}
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	for _, m := range in.Members {
		if m.Edit == nil && runsTests.MatchString(m.Does) && !notRuns.MatchString(m.Does) {
			return m.Name
		}
	}
	return ""
}

// teamFiles are the team files this session may use.
func (t *Task) teamFiles() []team.File {
	if t.Teams == nil {
		return nil
	}
	return t.Teams()
}

// SavedTeam is the team file called name.
func (t *Task) SavedTeam(name string) (team.Spec, error) {
	var names []string
	for _, f := range t.teamFiles() {
		if strings.EqualFold(f.Name, strings.TrimSpace(name)) {
			if f.Err != nil {
				return team.Spec{}, fmt.Errorf("%s: %w", f.Path, f.Err)
			}
			return f.Spec, nil
		}
		names = append(names, f.Name)
	}
	if len(names) == 0 {
		return team.Spec{}, fmt.Errorf("no team is called %q: none are saved (teams/<name>.md in the config directory, or .janetcode/teams/ in a trusted project)", name)
	}
	return team.Spec{}, fmt.Errorf("no team is called %q (there are: %s)", name, strings.Join(names, ", "))
}

// TeamAction controls the session's team: status, pause, resume, stop,
// message, dismiss or retry. fromUser says the words are the user's.
func (t *Task) TeamAction(action, member, text string, force, fromUser bool) (string, error) {
	t.mu.Lock()
	run := t.team
	t.mu.Unlock()
	if run == nil {
		return "", errors.New("no team has run in this session")
	}
	e := run.engine
	member = strings.TrimSpace(member)
	var err error
	var done string
	switch action {
	case "status":
		return t.teamStatus(run), nil
	case "pause":
		err, done = e.Pause(), "paused: members finish the model call they are in, then hold"
	case "resume":
		err, done = e.Resume(), "resumed"
	case "stop":
		err, done = e.Stop(), "stopping; what was done is kept, and the report follows"
	case "dismiss":
		if member == "" {
			return "", errors.New("say which member to dismiss")
		}
		err, done = e.Dismiss(member, force), member+" dismissed"
	case "retry":
		if member == "" {
			return "", errors.New("say which member to retry")
		}
		err, done = e.Retry(member), member+" tries again"
	case "message":
		text = t.Parent.PromptSecrets.Apply(text)
		if run.over() {
			return t.wakeMember(run, member, text)
		}
		var msg string
		msg, err = e.Message(member, text, fromUser)
		done = msg
	default:
		return "", fmt.Errorf("unknown action %q: status, pause, resume, stop, message, dismiss or retry", action)
	}
	if errors.Is(err, team.ErrOver) {
		return "", fmt.Errorf("the team %s has ended", run.name)
	}
	if err != nil {
		return "", err
	}
	return done, nil
}

// wakeMember sends a message to a member of a team that has ended, which
// works on it in the background as a finished subagent does. One who edits
// is continued, so that its changes come back as a patch.
func (t *Task) wakeMember(run *teamRun, member, text string) (string, error) {
	if member == "" {
		if member = run.engine.Spec().Coordinator; member == "" {
			return "", errors.New("say which member the message is for")
		}
	}
	id := t.memberID(member)
	t.mu.Lock()
	kid := t.children[id]
	edits := kid != nil && kid.member != nil && kid.wt != nil
	t.mu.Unlock()
	if !edits {
		return t.Message(context.Background(), id, text, DeliverSteer)
	}
	ctx := t.sessionCtx()
	t.running.Add(1)
	go func() {
		defer t.running.Done()
		out, err := t.Start(ctx, TaskInput{Description: member, Prompt: text, Continue: id})
		if err != nil {
			out = member + " could not be woken: " + err.Error()
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if ctx.Err() == nil {
			t.teamReports = append(t.teamReports, cleanTeamText(out))
		}
	}()
	return member + " was woken; its answer arrives as a background update", nil
}

// teamStatus is the team in a few lines.
func (t *Task) teamStatus(run *teamRun) string {
	s := run.engine.Status()
	spec := run.engine.Spec()
	var b strings.Builder
	fmt.Fprintf(&b, "team %s: %s", run.name, s.State)
	if s.Outcome != "" && s.Outcome != string(s.State) {
		b.WriteString(" (" + s.Outcome + ")")
	}
	if spec.Coordinator != "" {
		fmt.Fprintf(&b, ", %s coordinates, turn %d of %d", spec.Coordinator, s.Rounds+1, spec.Rounds()+1)
	} else {
		fmt.Fprintf(&b, ", flow %s, %d of %d rounds back", spec.Flow(), s.Rounds, spec.Rounds())
	}
	spent, known := run.Spent()
	if known {
		b.WriteString(", " + llm.FormatUSDPrecise(spent))
	}
	for _, m := range s.Members {
		id := run.members[m.Name].id
		t.mu.Lock()
		doing := ""
		if kid := t.children[id]; kid != nil && m.State == team.Working {
			doing = " · " + kid.last
		}
		t.mu.Unlock()
		fmt.Fprintf(&b, "\n  %s (%s): %s, %s%s", m.Name, id, m.State, textfmt.Plural(m.Turns, "turn"), doing)
		if m.Failed != "" {
			b.WriteString(" · " + textfmt.Clip(textfmt.OneLine(m.Failed), 100))
		}
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.report != "" {
		b.WriteString("\n\n" + run.report)
	}
	return b.String()
}

// teamUsage is /team's help line.
const teamUsage = "usage: /team [show <name> | run <name> <task> | status | pause | resume | stop | message [<member>] <text> | dismiss <member> [force] | retry <member> | save <name> [force]]"

// TeamCommand is /team, shared by the terminal and web UIs.
func (a *Agent) TeamCommand(ctx context.Context, arg string) cmdresult.Result {
	t := a.TaskTool()
	if t == nil {
		return cmdresult.Result{Error: "this session cannot run a team"}
	}
	note := func(s string, err error) cmdresult.Result {
		if err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		return cmdresult.Result{Notes: []string{s}}
	}
	verb, rest := cutWord(arg)
	switch verb {
	case "", "list":
		return cmdresult.Result{Sheet: t.teamList(), SheetTitle: "teams"}
	case "show":
		spec, err := t.SavedTeam(rest)
		if err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		text, err := spec.Render()
		if err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		return cmdresult.Result{Sheet: text, SheetTitle: "team " + spec.Name}
	case "run":
		name, prompt := cutWord(rest)
		if name == "" || prompt == "" {
			return cmdresult.Result{Error: "usage: /team run <name> <task>"}
		}
		spec, err := t.SavedTeam(name)
		if err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		// The roster is said as the team starts, by its own notice.
		if _, err := t.StartTeam(ctx, spec, prompt, false); err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		return cmdresult.Result{Tips: []string{"/team status · /agents watches the members"}}
	case "status":
		out, err := t.TeamAction("status", "", "", false, true)
		if err != nil {
			return cmdresult.Result{Error: err.Error()}
		}
		return cmdresult.Result{Sheet: out, SheetTitle: "team"}
	case "pause", "resume", "stop":
		return note(t.TeamAction(verb, "", "", false, true))
	case "retry":
		return note(t.TeamAction(verb, rest, "", false, true))
	case "dismiss":
		member, force := cutWord(rest)
		if force != "" && force != "force" {
			return cmdresult.Result{Error: "usage: /team dismiss <member> [force]"}
		}
		return note(t.TeamAction(verb, member, "", force == "force", true))
	case "message":
		// The first word is a member when the team has one of that name;
		// otherwise the whole of it is for the coordinator.
		member, text := cutWord(rest)
		if id := t.memberID(member); id == member {
			if _, ok := t.ChildLog(id); !ok {
				member, text = "", rest
			}
		}
		return note(t.TeamAction(verb, member, text, false, true))
	case "save":
		name, force := cutWord(rest)
		if name == "" || force != "" && force != "force" {
			return cmdresult.Result{Error: "usage: /team save <name> [force]"}
		}
		t.mu.Lock()
		spec := t.adhoc
		t.mu.Unlock()
		if spec == nil {
			return cmdresult.Result{Error: "no team has been described in this session: ask for one in words, then save it"}
		}
		path, err := team.Save(t.TeamDir, name, *spec, force == "force")
		return note("saved "+path, err)
	}
	return cmdresult.Result{Error: teamUsage}
}

// cutWord splits off the first word; the rest keeps its own lines.
func cutWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t\n")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i+1:])
}

func (t *Task) teamList() string {
	var b strings.Builder
	files := t.teamFiles()
	for _, f := range files {
		if f.Err != nil {
			fmt.Fprintf(&b, "%s (%s): cannot be used: %s: %v\n", f.Name, f.Source, f.Path, f.Err)
			continue
		}
		var names []string
		for _, m := range f.Spec.Members {
			names = append(names, m.Name)
		}
		fmt.Fprintf(&b, "%s (%s): %s", f.Name, f.Source, strings.Join(names, ", "))
		if f.Spec.Description != "" {
			b.WriteString(" · " + f.Spec.Description)
		}
		b.WriteString("\n")
	}
	if len(files) == 0 {
		b.WriteString("no saved teams. Ask for one in words (\"have a builder and a reviewer do this\"), or write teams/<name>.md in the config directory or .janetcode/teams/.\n")
	}
	b.WriteString(teamUsage)
	return b.String()
}
