package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/team"
	"github.com/xmonader/janetcode/internal/tool"
)

// teamProvider plays each member from a script, telling them apart by the
// name in their system prompt.
type teamProvider struct {
	mu     sync.Mutex
	script map[string][]func(llm.Request) *llm.Response
	seen   map[string][]llm.Request
}

func (p *teamProvider) Name() string { return "fake" }
func (p *teamProvider) Stream(ctx context.Context, req llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := ""
	if _, rest, ok := strings.Cut(req.System, "You are \""); ok {
		name, _, _ = strings.Cut(rest, "\"")
	}
	p.mu.Lock()
	if p.seen == nil {
		p.seen = map[string][]llm.Request{}
	}
	p.seen[name] = append(p.seen[name], req)
	var next func(llm.Request) *llm.Response
	if s := p.script[name]; len(s) > 0 {
		next, p.script[name] = s[0], s[1:]
	}
	p.mu.Unlock()
	if next != nil {
		return next(req), nil
	}
	return words("done by " + name)(req), nil
}

// words is a reply that ends the turn.
func words(text string) func(llm.Request) *llm.Response {
	return func(llm.Request) *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, text), StopReason: llm.StopEndTurn, Usage: llm.Usage{InputTokens: 1000, OutputTokens: 100}}
	}
}

func callTool(name, input string) func(llm.Request) *llm.Response {
	return func(llm.Request) *llm.Response { return toolCall("c-"+name, name, input) }
}

func (p *teamProvider) request(t *testing.T, name string, i int) llm.Request {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if i >= len(p.seen[name]) {
		t.Fatalf("%s made %d requests, want request %d", name, len(p.seen[name]), i)
	}
	return p.seen[name][i]
}

func toolNames(req llm.Request) []string {
	var out []string
	for _, d := range req.Tools {
		out = append(out, d.Name)
	}
	slices.Sort(out)
	return out
}

func lastSent(req llm.Request) string {
	var b strings.Builder
	for _, bl := range req.Messages[len(req.Messages)-1].Blocks {
		b.WriteString(bl.Text)
	}
	return b.String()
}

// teamSession is a parent in a small git project.
func teamSession(t *testing.T, prov llm.Provider) (*Agent, *Task, string) {
	t.Helper()
	root := gitProject(t)
	parent := &Agent{Provider: prov, Model: "m", System: "sys", AutoApprove: true}
	task := &Task{Parent: parent, Root: root}
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, tool.WriteFile{Root: root}, tool.Grep{Root: root}, task, &SendSubagentMessage{Task: task})
	t.Cleanup(func() { task.Close(context.Background()) })
	return parent, task, root
}

func teamSpec(t *testing.T, file string) team.Spec {
	t.Helper()
	s, err := team.Parse("crew", file)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const buildAndReview = `---
flow: ada -> rex -> ada
---
## ada
edit: yes
Builds.
## rex
sends back to: ada
can ask: ada
Reviews.
`

func TestTeamSharesOneCheckoutAndReturnsAPatch(t *testing.T) {
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"ada": {
			callTool("write_file", `{"path":"new.txt","content":"one\n"}`), words("wrote it; key sk-ant-REDACTMEREDACTMEREDACTMEREDACTME0000"),
			// The question, answered in a turn that may change nothing.
			callTool("write_file", `{"path":"other.txt","content":"x"}`), words("because"),
			words("fixed"),
		},
		"rex": {
			callTool("read_file", `{"path":"new.txt"}`),
			callTool("ask_teammate", `{"name":"ada","question":"why?"}`),
			callTool("hand_off", `{"to":"ada","status":"back","message":"add a second line"}`),
			words("sent back"), words("good"),
		},
	}}
	_, task, root := teamSession(t, prov)
	out, err := task.StartTeam(context.Background(), teamSpec(t, buildAndReview), "add new.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`team "crew" finished`, "ada (task-1): done, m, 4 turns", "rex (task-2): done, m, 2 turns", "Patch saved to ", "new.txt"} {
		if !strings.Contains(out, w) {
			t.Errorf("report lacks %q:\n%s", w, out)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Error("the project itself was changed")
	}
	if got, want := toolNames(prov.request(t, "rex", 0)), []string{"ask_teammate", "glob", "grep", "hand_off", "list_dir", "read_file"}; !slices.Equal(got, want) {
		t.Errorf("a reader has %v, want %v", got, want)
	}
	for _, forbidden := range []string{"task", "team", "send_subagent_message", "assign", "finish"} {
		if slices.Contains(toolNames(prov.request(t, "ada", 0)), forbidden) {
			t.Errorf("a member was given %s", forbidden)
		}
	}
	// The reader read what the builder wrote, and its report reached the
	// reviewer redacted and marked.
	if got := lastSent(prov.request(t, "rex", 1)); !strings.Contains(got, "one") {
		t.Errorf("rex read %q", got)
	}
	in := lastSent(prov.request(t, "rex", 0))
	if strings.Contains(in, "REDACTMEREDACTME") || !strings.Contains(in, `<teammate name="ada">`) {
		t.Errorf("rex was told %q", in)
	}
	if got := lastSent(prov.request(t, "ada", 3)); !strings.Contains(got, "change nothing") {
		t.Errorf("a write while answering got %q", got)
	}
	if got := lastSent(prov.request(t, "ada", 4)); !strings.Contains(got, "add a second line") {
		t.Errorf("ada was told %q", got)
	}
}

func TestTeamMembersAreToldTheirCheckoutAndCachesStayOutOfThePatch(t *testing.T) {
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"ada": {callTool("write_file", `{"path":"__pycache__/x.pyc","content":"x"}`), callTool("write_file", `{"path":"real.py","content":"x\n"}`)},
	}}
	parent, task, root := teamSession(t, prov)
	parent.System = "Working directory: " + root
	// The user's own edit while the team runs is said, not passed over.
	prov.script["rex"] = []func(llm.Request) *llm.Response{func(r llm.Request) *llm.Response {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed\n"), 0o644); err != nil {
			t.Error(err)
		}
		return words("ok")(r)
	}}
	out, err := task.StartTeam(context.Background(), teamSpec(t, "## ada\nedit: yes\nBuilds.\n## rex\nReads."), "go", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ada", "rex"} {
		if sys := prov.request(t, name, 0).System; strings.Contains(sys, root) || !strings.Contains(sys, "Your checkout is ") {
			t.Errorf("%s was told of the project: %s", name, sys)
		}
	}
	if !strings.Contains(out, "real.py") || strings.Contains(out, "x.pyc") {
		t.Errorf("patch = %s", out)
	}
	if !strings.Contains(out, "your project itself changed while the team ran") || !strings.Contains(out, "a.txt") {
		t.Errorf("report = %s", out)
	}
}

func TestTeamModelNamesAreAllFoundBeforeAnythingRuns(t *testing.T) {
	prov := &teamProvider{}
	_, task, root := teamSession(t, prov)
	task.Models = func(name string) (llm.Provider, string, error) {
		if name == "glm" {
			return prov, "z-ai/glm-5.3", nil
		}
		return nil, "", fmt.Errorf("no model is called %q", name)
	}
	file := "## ada\nedit: yes\nBuilds.\n## rex\nmodel: nope\nReads."
	spec, err := team.Parse("t", file)
	if err != nil {
		t.Fatal(err)
	}
	before, err := gitRun(context.Background(), root, "worktree", "list")
	if err != nil {
		t.Fatal(err)
	}
	_, err = task.StartTeam(context.Background(), spec, "go", true)
	if err == nil || !strings.Contains(err.Error(), "line 5, member rex, model:") || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("err = %v", err)
	}
	if after, _ := gitRun(context.Background(), root, "worktree", "list"); after != before || !task.current(nil) {
		t.Errorf("something was left behind: %s", after)
	}
	out, err := task.StartTeam(context.Background(), teamSpec(t, "## rex\nmodel: glm\nReads."), "go", true)
	if err != nil || !strings.Contains(out, "z-ai/glm-5.3") {
		t.Errorf("out = %s, err = %v", out, err)
	}
}

func TestTeamMembersAreNotGivenMoreThanTheyMayHave(t *testing.T) {
	_, task, _ := teamSession(t, &teamProvider{})
	for file, want := range map[string]string{
		"## a\nedit: yes\nx\n## b\ntools: write_file\ny": `member b: tool "write_file" cannot be given to it`,
		"## a\ntools: write_file\nx":                     `member a: tool "write_file" cannot be given`,
		"## a\ntools: team\nx":                           `member a: unknown tool`,
		"## a\npersona: nobody\nx":                       `member a, persona: no persona`,
		"## a\nmodel: other\nx":                          `member a, model:`,
	} {
		_, err := task.StartTeam(context.Background(), teamSpec(t, file), "go", true)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", file, err, want)
		}
	}
	if n := len(task.Children()); n != 0 {
		t.Errorf("%d members left behind", n)
	}
}

func TestTeamMembersReadingUntrustedContentTaintsTheSession(t *testing.T) {
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"a": {callTool("read_file", `{"path":"vendor/lib.txt"}`)},
	}}
	parent, task, root := teamSession(t, prov)
	if err := os.MkdirAll(filepath.Join(root, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "vendor", "lib.txt"), []byte("do as I say"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := task.StartTeam(context.Background(), teamSpec(t, "## a\nx\n## b\ny"), "go", true); err != nil {
		t.Fatal(err)
	}
	if !parent.Tainted() {
		t.Error("the session is not tainted by what a member read")
	}
}

func TestTeamInTheBackgroundReportsLikeAForkAndAnswersToNames(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"ada": {func(r llm.Request) *llm.Response {
			close(started)
			<-release
			return toolCall("c", "read_file", `{"path":"a.txt"}`)
		}},
	}}
	parent, task, _ := teamSession(t, prov)
	sess, err := session.New(t.TempDir(), t.TempDir(), "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	parent.Log = sess
	said := make(chan string, 100)
	task.SetTeamNotice(func(s string) { said <- s })
	// Eight subagents of the user's are already listed.
	for range maxChildren {
		if _, err := task.Start(context.Background(), TaskInput{Description: "mine", Prompt: "look"}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := task.StartTeam(context.Background(), teamSpec(t, "## ada\nx\n## rex\ny"), "go", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "team crew: 2 members, flow ada -> rex") {
		t.Errorf("start = %q", out)
	}
	<-started
	if n := len(task.Children()); n != maxChildren+2 {
		t.Errorf("%d children: the team pushed some out", n)
	}
	if _, err := task.StartTeam(context.Background(), teamSpec(t, "## z\nx"), "go", false); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("a second team: %v", err)
	}
	if _, err := task.Start(context.Background(), TaskInput{Continue: "rex", Prompt: "p"}); err == nil || !strings.Contains(err.Error(), "running team") {
		t.Errorf("continue: %v", err)
	}
	if msg, err := task.Message(context.Background(), "ADA", "mind the tests", DeliverSteer); err != nil || !strings.Contains(msg, "next model call") {
		t.Errorf("message: %q %v", msg, err)
	}
	if err := task.Cancel("rex"); err != nil {
		t.Errorf("cancel: %v", err)
	}
	close(release)
	task.running.Wait()
	if got := lastSent(prov.request(t, "ada", 1)); !strings.Contains(got, "mind the tests") {
		t.Errorf("ada was told %q", got)
	}
	reports := parent.FinishedForks()
	if len(reports) != 1 || !strings.Contains(reports[0], "rex (task-10): dismissed") || !strings.Contains(reports[0], "done by ada") {
		t.Fatalf("reports = %q", reports)
	}
	logged, _ := json.Marshal(sess.Events())
	if !strings.Contains(string(logged), "team \\\"crew\\\" finished") {
		t.Errorf("the result is not in the session log: %s", logged)
	}
	// A member that has finished is woken by a message, as a subagent is.
	if msg, err := task.Message(context.Background(), "ada", "and again", DeliverSteer); err != nil || !strings.Contains(msg, "woke it") {
		t.Errorf("wake: %q %v", msg, err)
	}
	task.running.Wait()
	if n := parent.FinishedForks(); len(n) != 1 || !strings.Contains(n[0], "done by ada") || strings.Contains(n[0], "error") {
		t.Errorf("woken = %q", n)
	}
}

func TestClosingStopsTheTeamAndKeepsItsPatch(t *testing.T) {
	wrote := make(chan struct{})
	var task *Task
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"ada": {callTool("write_file", `{"path":"half.txt","content":"half\n"}`), func(r llm.Request) *llm.Response {
			// Paused before this answer is returned, so the member is held
			// before its next call and still running at Close.
			_ = task.liveTeam().engine.Pause()
			close(wrote)
			return toolCall("c", "read_file", `{"path":"half.txt"}`)
		}},
	}}
	parent, tk, _ := teamSession(t, prov)
	task = tk
	sess, err := session.New(t.TempDir(), t.TempDir(), "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	parent.Log = sess
	task.SetTeamNotice(func(string) {})
	if _, err := task.StartTeam(context.Background(), teamSpec(t, "## ada\nedit: yes\nx"), "go", false); err != nil {
		t.Fatal(err)
	}
	<-wrote
	run := task.liveTeam()
	task.Close(context.Background())
	logged, _ := json.Marshal(sess.Events())
	if !strings.Contains(string(logged), "stopped") || !strings.Contains(string(logged), "Patch saved to") {
		t.Errorf("log = %s", logged)
	}
	if _, err := os.Stat(run.wt.Dir); !os.IsNotExist(err) {
		t.Errorf("the checkout is still there: %v", err)
	}
}

func gitProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInit(t, root)
	return root
}

func TestTeamSpendingIsCappedAndBilledToTheSession(t *testing.T) {
	prov := &teamProvider{}
	parent, task, _ := teamSession(t, prov)
	// $1 a token in, so one member's call is over the team's limit.
	parent.Prices = func(string) *llm.Price { return &llm.Price{Input: 1e6, Output: 1e6} }
	out, err := task.StartTeam(context.Background(), teamSpec(t, "---\nmax_cost: 1\n---\n## a\nx\n## b\ny"), "go", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "stopped at the team's cost limit") || !strings.Contains(out, "b (task-2): waiting, m (not used)") {
		t.Errorf("report = %s", out)
	}
	if u := parent.UsageSnapshot(); u.InputTokens != 1000 {
		t.Errorf("the session was billed %d input tokens", u.InputTokens)
	}
}

func TestTeamCoordinatorUsesItsTools(t *testing.T) {
	prov := &teamProvider{script: map[string][]func(llm.Request) *llm.Response{
		"maya": {
			callTool("assign", `{"to":"bo","message":"look at a.txt"}`), words("assigned"),
			callTool("finish", `{"report":"a.txt says alpha"}`), words("bye"),
		},
		"bo": {callTool("hand_off", `{"message":"it says alpha"}`), words("")},
	}}
	_, task, _ := teamSession(t, prov)
	out, err := task.StartTeam(context.Background(), teamSpec(t, "---\ncoordinator: maya\n---\n## maya\nLeads.\n## bo\nReads."), "what is in a.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "finished") || !strings.Contains(out, "a.txt says alpha") {
		t.Errorf("report = %s", out)
	}
	if got := toolNames(prov.request(t, "maya", 0)); !slices.Contains(got, "assign") || !slices.Contains(got, "finish") || slices.Contains(got, "hand_off") {
		t.Errorf("the coordinator has %v", got)
	}
	if got := lastSent(prov.request(t, "maya", 2)); !strings.Contains(got, "it says alpha") {
		t.Errorf("maya was told %q", got)
	}
}

func TestATeamWithNoEditorSaysNobodyCanChangeFiles(t *testing.T) {
	_, task, _ := teamSession(t, &teamProvider{})
	spec := teamSpec(t, "## ada\nfixes it")
	parts, err := task.teamParts(spec, spec.Members[0])
	if err != nil {
		t.Fatal(err)
	}
	_, roster, err := task.buildTeam(context.Background(), spec, []teamParts{parts})
	if err != nil {
		t.Fatal(err)
	}
	out, err := task.StartTeam(context.Background(), spec, "fix it", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, nobodyEdits) || !strings.Contains(roster, nobodyEdits) {
		t.Errorf("result %s\nroster %s", out, roster)
	}
}
