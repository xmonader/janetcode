package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	agentprofile "github.com/xmonader/janetcode/internal/skill/profile"
	"github.com/xmonader/janetcode/internal/tool"
)

// searchProvider plays subagents that make calls one after another and
// then report every result they got. It keeps each subagent request. A
// request without tool_search's subject, from the parent, fans out tasks.
type searchProvider struct {
	calls  [][2]string // name, input
	mu     sync.Mutex
	reqs   []llm.Request
	hangAt int // the step that never answers, 0 for none
	hung   chan struct{}
}

func (p *searchProvider) Name() string { return "fake" }
func (p *searchProvider) Stream(ctx context.Context, req llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	step := 0
	var results []string
	for _, m := range req.Messages {
		if m.Role == llm.RoleAssistant {
			step++
		}
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				results = append(results, b.Text)
			}
		}
	}
	if req.Messages[0].Text() == "fan out" {
		if step == 0 {
			r := toolCall("p1", "task", `{"description":"one","prompt":"find one"}`)
			r.Message.Blocks = append(r.Message.Blocks, llm.Block{Type: llm.BlockToolUse, ID: "p2", Name: "task", Input: json.RawMessage(`{"description":"two","prompt":"find two"}`)})
			return r, nil
		}
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, strings.Join(results, "\n")), StopReason: llm.StopEndTurn}, nil
	}
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	hang := p.hangAt > 0 && step == p.hangAt
	if hang {
		p.hangAt = 0
	}
	p.mu.Unlock()
	if hang {
		close(p.hung)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if step < len(p.calls) {
		return toolCall("c"+string(rune('a'+step)), p.calls[step][0], p.calls[step][1]), nil
	}
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "REPORT\n"+strings.Join(results, "\n---\n")), StopReason: llm.StopEndTurn}, nil
}

func (p *searchProvider) tools(i int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var names []string
	for _, d := range p.reqs[i].Tools {
		names = append(names, d.Name)
	}
	return names
}

func (p *searchProvider) description(name string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.reqs[0].Tools {
		if d.Name == name {
			return d.Description
		}
	}
	return ""
}

var loadThenGrep = [][2]string{{"tool_search", `{"query":"grep"}`}, {"grep", `{"pattern":"alph"}`}}

// searchParent is a session as janetcode builds one: the finders deferred
// behind tool_search.
func searchParent(t *testing.T, root string, p llm.Provider, deferred ...tool.Tool) (*Agent, *Task) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := &Agent{Provider: p, Model: "m", System: "sys", AutoApprove: true}
	task := &Task{Parent: parent}
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: root}, task)
	for _, d := range deferred {
		parent.Tools.AddDeferred(d)
	}
	parent.Tools.Add(&tool.ToolSearch{Registry: parent.Tools})
	return parent, task
}

func finders(root string) []tool.Tool {
	return []tool.Tool{tool.Grep{Root: root}, tool.Glob{Root: root}, tool.WriteFile{Root: root}}
}

func wantParentUnchanged(t *testing.T, parent *Agent, before []llm.ToolDef) {
	t.Helper()
	if after := parent.Tools.Defs(); !reflect.DeepEqual(before, after) {
		t.Errorf("parent's tool list changed: %v", parent.Tools.Names())
	}
	if n := parent.Tools.Activations(); n != 0 {
		t.Errorf("a subagent loaded %d tools into the parent", n)
	}
}

func TestSubagentLoadsAndCallsDeferredTool(t *testing.T) {
	for name, input := range map[string]string{
		"explore": `{"description":"d","prompt":"find","agent":"explore"}`,
		"fork":    `{"description":"d","prompt":"find","fork":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p := &searchProvider{calls: loadThenGrep}
			parent, task := searchParent(t, root, p, finders(root)...)
			before := parent.Tools.Defs()
			out, err := runTask(task, input)
			if err != nil {
				t.Fatal(err)
			}
			if name == "fork" { // runs in the background
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if !task.Wait(ctx) {
					t.Fatal("the fork did not finish")
				}
				task.mu.Lock()
				kid := task.children["task-1"]
				task.mu.Unlock()
				out = lastAssistantText(kid.agent.MessagesSnapshot())
			}
			if !strings.Contains(out, "a.txt:1:") || strings.Contains(out, "Unknown tool") {
				t.Fatalf("grep gave no real output: %s", out)
			}
			if !slices.Contains(p.tools(1), "grep") {
				t.Errorf("grep was not sent after loading: %v", p.tools(1))
			}
			wantParentUnchanged(t, parent, before)
		})
	}
}

func TestSubagentSearchCannotLoadWhatItMayNotHave(t *testing.T) {
	root := t.TempDir()
	p := &searchProvider{calls: [][2]string{
		{"tool_search", `{"query":"write_file glob team"}`},
		{"write_file", `{"path":"new.txt","content":"x"}`},
		{"glob", `{"pattern":"*.txt"}`},
		{"tool_search", `{"query":""}`},
	}}
	parent, task := searchParent(t, root, p, finders(root)...)
	parent.Tools.AddDeferred(&TeamTool{Task: task})
	task.Profiles = func() []agentprofile.Profile {
		return []agentprofile.Profile{{Name: "noglob", Disallowed: []string{"glob"}, Body: "look"}}
	}
	before := parent.Tools.Defs()
	out, err := runTask(task, `{"description":"d","prompt":"find","agent":"noglob"}`)
	if err != nil {
		t.Fatal(err)
	}
	desc := p.description("tool_search")
	for _, name := range []string{"write_file", "glob", "team"} {
		if strings.Contains(desc, name) {
			t.Errorf("tool_search advertises %s: %s", name, desc)
		}
		if strings.Contains(out, "## "+name) || strings.Contains(out, "\n"+name+"\t") {
			t.Errorf("tool_search offered %s: %s", name, out)
		}
		for i := range p.reqs {
			if slices.Contains(p.tools(i), name) {
				t.Errorf("request %d carries %s", i, name)
			}
		}
	}
	if !strings.Contains(desc, "grep") {
		t.Errorf("tool_search does not name grep: %s", desc)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Error("a read-only subagent wrote a file")
	}
	wantParentUnchanged(t, parent, before)
}

func TestSubagentWithNothingToLoadHasNoSearch(t *testing.T) {
	root := t.TempDir()
	for name, input := range map[string]string{
		"only mutating deferred": `{"description":"d","prompt":"find"}`,
		"a named tool list":      `{"description":"d","prompt":"find","tools":["read_file","tool_search"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := &searchProvider{}
			deferred := []tool.Tool{tool.WriteFile{Root: root}}
			if name == "a named tool list" {
				deferred = finders(root)
			}
			_, task := searchParent(t, root, p, deferred...)
			if _, err := runTask(task, input); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(p.tools(0), "tool_search") {
				t.Errorf("tool_search with nothing to load: %v", p.tools(0))
			}
		})
	}
}

func TestParallelSubagentsLoadTheirOwnTools(t *testing.T) {
	root := t.TempDir()
	p := &searchProvider{calls: loadThenGrep}
	parent, _ := searchParent(t, root, p, finders(root)...)
	parent.ContextWindow = 200_000
	before := parent.Tools.Defs()
	if err := parent.Run(context.Background(), "fan out", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	final := parent.Messages[len(parent.Messages)-1].Text()
	if strings.Count(final, "a.txt:1:") != 2 {
		t.Fatalf("both subagents should have grepped: %s", final)
	}
	wantParentUnchanged(t, parent, before)
}

func TestResumedSubagentKeepsToolSearch(t *testing.T) {
	f := newResumeFixture(t)
	p := &searchProvider{calls: [][2]string{{"read_file", `{"path":"a.txt"}`}}, hangAt: 1, hung: make(chan struct{})}
	process := func() *Task {
		parent, task := f.process(p)
		parent.Tools = tool.NewRegistry(tool.ReadFile{Root: f.root}, task)
		parent.Tools.AddDeferred(tool.Grep{Root: f.root})
		parent.Tools.Add(&tool.ToolSearch{Registry: parent.Tools})
		return task
	}
	task := process()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = task.Run(ctx, json.RawMessage(`{"description":"map","prompt":"explore first"}`))
	}()
	<-p.hung
	// The second process reads what the first saved before the first ends.
	p.calls = append(p.calls, loadThenGrep...)
	out, err := runTask(process(), continueOne)
	cancel()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt:1:") {
		t.Fatalf("resumed subagent could not load grep: %s", out)
	}
}

func TestSideConversationHoldsNoDeferredTools(t *testing.T) {
	root := t.TempDir()
	parent, _ := searchParent(t, root, &searchProvider{}, finders(root)...)
	side, err := parent.OpenSide()
	if err != nil {
		t.Fatal(err)
	}
	reg := side.kid.agent.Tools
	for _, name := range []string{"write_file", "grep", "tool_search"} {
		if _, ok := reg.Get(name); ok {
			t.Errorf("side conversation holds %s", name)
		}
	}
}
