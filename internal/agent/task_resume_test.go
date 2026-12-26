package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// resumeProvider reads a file on a child's first call. While hang is set
// it then never answers, as a process about to be killed; otherwise it
// reports. It keeps every request it was sent.
type resumeProvider struct {
	mu   sync.Mutex
	hang chan struct{} // closed once the hanging call is in
	reqs []llm.Request
}

func (p *resumeProvider) Name() string { return "fake" }
func (p *resumeProvider) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	hang := p.hang
	p.mu.Unlock()
	usage := llm.Usage{InputTokens: 100, OutputTokens: 10}
	if len(req.Messages) == 1 {
		r := toolCall("c1", "read_file", `{"path":"a.txt"}`)
		r.Usage = usage
		return r, nil
	}
	if hang != nil {
		close(hang)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "REPORT done"), StopReason: llm.StopEndTurn, Usage: usage}, nil
}

func (p *resumeProvider) last() llm.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reqs[len(p.reqs)-1]
}

type resumeFixture struct {
	t    *testing.T
	root string
	sess *session.Session
}

func newResumeFixture(t *testing.T) *resumeFixture {
	f := &resumeFixture{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := session.New(t.TempDir(), f.root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureWritten(); err != nil {
		t.Fatal(err)
	}
	f.sess = s
	return f
}

// process is one janetcode on the fixture's session.
func (f *resumeFixture) process(p llm.Provider) (*Agent, *Task) {
	parent := &Agent{Provider: p, Model: "m", System: "sys", AutoApprove: true}
	parent.SetLog(f.sess)
	parent.Attempts = OpenAttempts(AttemptsPath(f.sess.Path()))
	parent.ReconcileAttempts()
	task := &Task{Parent: parent}
	parent.Tools = tool.NewRegistry(tool.ReadFile{Root: f.root}, tool.Grep{Root: f.root}, tool.WriteFile{Root: f.root}, task)
	return parent, task
}

func (f *resumeFixture) saved() []string { return session.SubagentPaths(f.sess.Path()) }

// killed starts a subagent and leaves it hanging after its first step.
func (f *resumeFixture) killed() {
	p := &resumeProvider{hang: make(chan struct{})}
	_, task := f.process(p)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = task.Run(ctx, json.RawMessage(`{"description":"map","prompt":"explore first"}`))
	}()
	f.t.Cleanup(func() { cancel(); <-done })
	<-p.hang
}

func runTask(task *Task, input string) (string, error) {
	return task.Run(context.Background(), json.RawMessage(input))
}

const continueOne = `{"description":"map","prompt":"now finish","continue":"task-1"}`

func TestResumeKilledSubagent(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	if got := f.saved(); len(got) != 1 {
		t.Fatalf("saved = %v", got)
	}
	if st, err := os.Stat(f.saved()[0]); err != nil || (st.Mode().Perm() != 0o600 && os.PathSeparator == '/') {
		t.Fatalf("mode: %v %v", st, err)
	}

	p := &resumeProvider{}
	parent, task := f.process(p)
	if n := parent.OrphanNotice(); !strings.Contains(n, "task continue=task-1") {
		t.Fatalf("notice = %q", n)
	}
	out, err := runTask(task, continueOne)
	if err != nil || !strings.Contains(out, "REPORT done") {
		t.Fatalf("out = %q, %v", out, err)
	}
	req := p.last()
	var sent []string
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			sent = append(sent, b.Text+b.Name)
		}
	}
	all := strings.Join(sent, "\n")
	for _, want := range []string{"explore first", "read_file", "alpha", "now finish"} {
		if !strings.Contains(all, want) {
			t.Errorf("request lacks %q: %s", want, all)
		}
	}
	for _, d := range req.Tools {
		if d.Name == "write_file" || d.Name == "task" {
			t.Errorf("restored child has %s", d.Name)
		}
	}
	// The dead process never billed its step; it and this call are, once.
	if got := parent.UsageSnapshot().InputTokens; got != 200 {
		t.Errorf("billed %d input tokens, want 200", got)
	}
	if got := f.saved(); len(got) != 0 {
		t.Errorf("finished subagent left %v", got)
	}
}

func TestResumeDoesNotReuseIDs(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	before, err := os.ReadFile(f.saved()[0])
	if err != nil {
		t.Fatal(err)
	}
	_, task := f.process(&resumeProvider{})
	out, err := runTask(task, `{"description":"other","prompt":"explore other"}`)
	if err != nil || !strings.Contains(out, "id=task-2") {
		t.Fatalf("out = %q, %v", out, err)
	}
	if after, _ := os.ReadFile(session.SubagentPath(f.sess.Path(), "task-1")); string(after) != string(before) {
		t.Fatal("the saved subagent was written over")
	}
	// task-2 finished and has no file, but its number is not free.
	_, task = f.process(&resumeProvider{})
	if out, err = runTask(task, `{"description":"third","prompt":"explore third"}`); err != nil || !strings.Contains(out, "id=task-3") {
		t.Fatalf("out = %q, %v", out, err)
	}
}

func TestFinishedSubagentLeavesNoFile(t *testing.T) {
	f := newResumeFixture(t)
	_, task := f.process(&resumeProvider{})
	if _, err := runTask(task, `{"description":"map","prompt":"explore"}`); err != nil {
		t.Fatal(err)
	}
	if got := f.saved(); len(got) != 0 {
		t.Fatalf("saved = %v", got)
	}
}

func TestResumeRefusesBadFiles(t *testing.T) {
	for name, tc := range map[string]struct{ data, want string }{
		"corrupt": {`{"version":1,`, "could not be read"},
		"future":  {`{"version":99}`, "unknown format version 99"},
		"empty":   {`{"version":1,"id":"task-1","session":"SID"}`, "holds no conversation"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			data := strings.ReplaceAll(tc.data, "SID", f.sess.Meta.ID)
			if err := os.WriteFile(session.SubagentPath(f.sess.Path(), "task-1"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, task := f.process(&resumeProvider{})
			if _, err := runTask(task, continueOne); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// rewrite changes the saved task-1 as if it had been saved that way.
func (f *resumeFixture) rewrite(change func(*savedChild)) {
	f.rewriteFile(session.SubagentPath(f.sess.Path(), "task-1"), change)
}

func (f *resumeFixture) rewriteFile(path string, change func(*savedChild)) {
	var s savedChild
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	change(&s)
	if data, err = json.Marshal(s); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func TestResumeNeverWidensToolsAndReplacesAMissingModel(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	f.rewrite(func(s *savedChild) {
		s.Tools = []string{"read_file", "write_file", "task", "gone"}
		s.Model = "old-model"
	})
	p := &resumeProvider{}
	_, task := f.process(p)
	out, err := runTask(task, continueOne)
	if err != nil || !strings.Contains(out, "old-model is not available, so it runs on m") {
		t.Fatalf("out = %q, %v", out, err)
	}
	var names []string
	for _, d := range p.last().Tools {
		names = append(names, d.Name)
	}
	if p.last().Model != "m" || slices.Contains(names, "write_file") || slices.Contains(names, "task") || !slices.Contains(names, "read_file") {
		t.Fatalf("model %s tools %v", p.last().Model, names)
	}
}

func TestResumeNotForForkedSessionOrEditors(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	fork, err := session.Fork(filepath.Dir(f.sess.Path()), f.sess, "")
	if err != nil {
		t.Fatal(err)
	}
	orig := f.saved()
	f2 := &resumeFixture{t: t, root: f.root, sess: fork}
	_, task := f2.process(&resumeProvider{})
	if _, err := runTask(task, continueOne); err == nil || !strings.Contains(err.Error(), "no subagent") {
		t.Fatalf("fork continued the parent's subagent: %v", err)
	}
	if !slices.Equal(f.saved(), orig) {
		t.Fatalf("the original's files changed: %v", f.saved())
	}

	g := newResumeFixture(t)
	a := OpenAttempts(AttemptsPath(g.sess.Path()))
	a.Begin(Attempt{Child: "task-1", Edit: true})
	a.Begin(Attempt{Child: "task-2", Fork: true})
	parent, task := g.process(&resumeProvider{})
	n := parent.OrphanNotice()
	if !strings.Contains(n, "editing subagent: it cannot be continued") || !strings.Contains(n, "a fork: it cannot be continued") {
		t.Fatalf("notice = %q", n)
	}
	for id, want := range map[string]string{"task-1": "editing subagent and cannot", "task-2": "a fork and cannot"} {
		if _, err := runTask(task, `{"prompt":"x","continue":"`+id+`"}`); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", id, err)
		}
	}
}

func TestResumeSaveFailureIsSaidOnceAndIgnored(t *testing.T) {
	f := newResumeFixture(t)
	parent, task := f.process(&resumeProvider{})
	var notices []string
	parent.setEmitter(func(e Event) { notices = append(notices, e.Text) })
	prev := maxSavedBytes
	maxSavedBytes = 10
	defer func() { maxSavedBytes = prev }()
	out, err := runTask(task, `{"description":"map","prompt":"explore"}`)
	if err != nil || !strings.Contains(out, "REPORT done") {
		t.Fatalf("out = %q, %v", out, err)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "could not save subagent") {
		t.Fatalf("notices = %q", notices)
	}
}

func TestResumeKeepsOnlySoManyFiles(t *testing.T) {
	f := newResumeFixture(t)
	prev := maxSavedFiles
	maxSavedFiles = 2
	defer func() { maxSavedFiles = prev }()
	_, task := f.process(&resumeProvider{})
	for _, id := range []string{"task-7", "task-8", "task-9"} {
		child, err := task.child(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		kid := &subagent{agent: child, saved: task.newSaved(id, "", "general", nil, nil)}
		task.save(kid, llm.Usage{})
	}
	if got := f.saved(); len(got) != 2 || !slices.Contains(got, session.SubagentPath(f.sess.Path(), "task-9")) {
		t.Fatalf("saved = %v", got)
	}
}

func TestDeleteSessionRemovesSavedSubagents(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	file := f.saved()[0]
	tmp := filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".tmp-1")
	if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := session.Delete(filepath.Dir(f.sess.Path()), f.sess.Meta.ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, tmp} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", p, err)
		}
	}
}

// A cancelled subagent keeps its file, and what was billed when it was
// cancelled is not billed again by the process that continues it.
func TestResumeCancelledSubagentBillsOnce(t *testing.T) {
	f := newResumeFixture(t)
	p := &resumeProvider{hang: make(chan struct{})}
	parent, task := f.process(p)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-p.hang; cancel() }()
	_, _ = task.Run(ctx, json.RawMessage(`{"description":"map","prompt":"explore first"}`))
	if got := f.saved(); len(got) != 1 {
		t.Fatalf("saved = %v", got)
	}
	first := parent.UsageSnapshot().InputTokens

	// The next process restores the session's usage from its log.
	parent, task = f.process(&resumeProvider{})
	if _, err := runTask(task, continueOne); err != nil {
		t.Fatal(err)
	}
	if got := parent.UsageSnapshot().InputTokens; got != first+100 {
		t.Errorf("billed %d input tokens, want %d", got, first+100)
	}
}

// Opening another session in the same process closes and reports what was
// left open in that one.
func TestOpenSessionOffersTheSavedSubagent(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	other := newResumeFixture(t)
	parent, task := other.process(&resumeProvider{})
	if err := parent.OpenSession(f.sess, nil); err != nil {
		t.Fatal(err)
	}
	if n := parent.OrphanNotice(); !strings.Contains(n, "task continue=task-1") {
		t.Fatalf("notice = %q", n)
	}
	if _, err := runTask(task, continueOne); err != nil {
		t.Fatal(err)
	}
}

// A last save that fails takes the older copy with it, which would
// otherwise bill again what this run has billed.
func TestResumeDropsAStaleCopy(t *testing.T) {
	f := newResumeFixture(t)
	_, task := f.process(&resumeProvider{})
	child, err := task.child(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	kid := &subagent{agent: child, saved: task.newSaved("task-1", "", "general", nil, nil)}
	if err := task.save(kid, llm.Usage{}); err != nil {
		t.Fatal(err)
	}
	prev := maxSavedBytes
	maxSavedBytes = 10
	defer func() { maxSavedBytes = prev }()
	task.settle(kid, llm.Usage{}, false)
	if got := f.saved(); len(got) != 0 {
		t.Fatalf("saved = %v", got)
	}
}

// recoverProvider asks for two subagents with one description at once.
// Each reads a file, then either hangs (hung is told) or reports the
// brief it was given.
type recoverProvider struct {
	mu     sync.Mutex
	hung   chan struct{} // nil: nothing hangs
	briefs []llm.Request // the subagents' requests
	parent []llm.Request
}

func (p *recoverProvider) Name() string { return "fake" }
func (p *recoverProvider) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	first := req.Messages[0].Text()
	if !strings.HasPrefix(first, "explore") {
		p.mu.Lock()
		p.parent = append(p.parent, req)
		p.mu.Unlock()
		if len(req.Messages) > 1 {
			return text("parent done"), nil
		}
		r := toolCall("p1", "task", `{"description":"map","prompt":"explore one"}`)
		r.Message.Blocks = append(r.Message.Blocks, llm.Block{Type: llm.BlockToolUse, ID: "p2", Name: "task", Input: json.RawMessage(`{"description":"map","prompt":"explore two"}`)})
		return r, nil
	}
	p.mu.Lock()
	p.briefs = append(p.briefs, req)
	p.mu.Unlock()
	if len(req.Messages) == 1 {
		return toolCall("c1", "read_file", `{"path":"a.txt"}`), nil
	}
	if p.hung != nil {
		p.hung <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return text("REPORT of " + first), nil
}

// crashed runs a turn that asks for two subagents and leaves both hanging.
func (f *resumeFixture) crashed() {
	p := &recoverProvider{hung: make(chan struct{}, 2)}
	parent, _ := f.process(p)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = parent.Run(ctx, "go", func(Event) {})
	}()
	f.t.Cleanup(func() { cancel(); <-done })
	<-p.hung
	<-p.hung
}

// recover reopens the fixture's session and carries the dead turn on,
// returning the text of each tool result by call id.
func (f *resumeFixture) recover(p *recoverProvider) map[string][]string {
	s, msgs, err := session.Open(filepath.Dir(f.sess.Path()), f.sess.Meta.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	f.sess = s
	parent, _ := f.process(p)
	parent.setMessages(msgs)
	if err := parent.ContinueInterrupted(context.Background(), func(Event) {}); err != nil {
		f.t.Fatal(err)
	}
	results := map[string][]string{}
	for _, m := range parent.Messages {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				results[b.ToolUseID] = append(results[b.ToolUseID], b.Text)
			}
		}
	}
	return results
}

func TestRecoverContinuesSavedSubagents(t *testing.T) {
	f := newResumeFixture(t)
	f.crashed()
	p := &recoverProvider{}
	results := f.recover(p)
	for id, brief := range map[string]string{"p1": "explore one", "p2": "explore two"} {
		if got := results[id]; len(got) != 1 || !strings.Contains(got[0], "REPORT of "+brief) {
			t.Errorf("%s results = %q", id, got)
		}
	}
	if len(p.briefs) != 2 {
		t.Fatalf("subagent calls = %d, want one more for each", len(p.briefs))
	}
	for _, req := range p.briefs {
		last := req.Messages[len(req.Messages)-1].Text()
		if len(req.Messages) < 3 || !strings.HasPrefix(req.Messages[0].Text(), "explore") || !strings.Contains(last, "interrupted") {
			t.Errorf("not a continuation: %d messages, first %q, last %q", len(req.Messages), req.Messages[0].Text(), last)
		}
	}
	if got := f.saved(); len(got) != 0 {
		t.Errorf("saved = %v", got)
	}
	// The notice the model gets does not ask it to continue them itself.
	heard := p.parent[len(p.parent)-1].Messages
	if last := heard[len(heard)-1]; !strings.Contains(fmt.Sprint(last.Blocks), "is being continued now") {
		t.Errorf("notice = %v", last.Blocks)
	}
}

// Without a copy that can be trusted to be the call's own, the call is run
// again as before.
func TestRecoverRunsAgainWhenTheCopyIsUnsure(t *testing.T) {
	for name, spoil := range map[string]func(f *resumeFixture){
		"no file": func(f *resumeFixture) {
			for _, p := range f.saved() {
				_ = os.Remove(p)
			}
		},
		"unreadable": func(f *resumeFixture) {
			for _, p := range f.saved() {
				_ = os.WriteFile(p, []byte("{"), 0o600)
			}
		},
		"two claim one call": func(f *resumeFixture) {
			for _, p := range f.saved() {
				f.rewriteFile(p, func(s *savedChild) { s.Call, s.Prompt = "p1", "explore one" })
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			f.crashed()
			spoil(f)
			p := &recoverProvider{}
			results := f.recover(p)
			for id := range map[string]bool{"p1": true, "p2": true} {
				if got := results[id]; len(got) != 1 || !strings.Contains(got[0], "run again") {
					t.Errorf("%s results = %q", id, got)
				}
			}
		})
	}
}

// A brief that compaction took out of the history is said again.
func TestRecoverRestatesACompactedBrief(t *testing.T) {
	f := newResumeFixture(t)
	f.crashed()
	for _, p := range f.saved() {
		f.rewriteFile(p, func(s *savedChild) {
			s.Messages[0] = llm.HarnessMessage(llm.RoleUser, "explore: summary of earlier work")
		})
	}
	p := &recoverProvider{}
	f.recover(p)
	var said []string
	for _, req := range p.briefs {
		said = append(said, req.Messages[len(req.Messages)-1].Text())
	}
	all := strings.Join(said, "|")
	if !strings.Contains(all, "original job was:\nexplore one") || !strings.Contains(all, "original job was:\nexplore two") {
		t.Fatalf("said = %q", all)
	}
}

// The orphan notice goes with the recovered results, so each call is
// answered once.
func TestRecoverAnswersEachCallOnce(t *testing.T) {
	f := newResumeFixture(t)
	f.crashed()
	results := f.recover(&recoverProvider{})
	for _, id := range []string{"p1", "p2"} {
		if got := results[id]; len(got) != 1 {
			t.Errorf("%s results = %q", id, got)
		}
	}
}

// A process killed while recovery was continuing a subagent leaves it to
// the next recovery, which continues it again.
func TestRecoverContinuesAfterASecondCrash(t *testing.T) {
	f := newResumeFixture(t)
	f.crashed()
	s, msgs, err := session.Open(filepath.Dir(f.sess.Path()), f.sess.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.sess = s
	hang := &recoverProvider{hung: make(chan struct{}, 2)}
	parent, _ := f.process(hang)
	parent.setMessages(msgs)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = parent.ContinueInterrupted(ctx, func(Event) {})
	}()
	t.Cleanup(func() { cancel(); <-done })
	<-hang.hung

	p := &recoverProvider{}
	results := f.recover(p)
	for _, id := range []string{"p1", "p2"} {
		if got := results[id]; len(got) != 1 || !strings.Contains(got[0], "continued after the session restarted") {
			t.Errorf("%s results = %q", id, got)
		}
	}
}

// A saved model id ran once. The name matching not finding it again (a
// list that cannot be read now) does not move the child to another model.
func TestResumeKeepsAModelOnlyTheConfigRoutes(t *testing.T) {
	f := newResumeFixture(t)
	f.killed()
	f.rewrite(func(s *savedChild) { s.Model = "unlisted-model" })
	p := &resumeProvider{}
	parent, task := f.process(p)
	task.Models = func(string) (llm.Provider, string, error) { return nil, "", errors.New("no model matches") }
	parent.Route = func(name string) (llm.Provider, string, error) { return p, name, nil }
	out, err := runTask(task, continueOne)
	if err != nil || strings.Contains(out, "not available") || p.last().Model != "unlisted-model" {
		t.Fatalf("out = %q, %v", out, err)
	}
}
