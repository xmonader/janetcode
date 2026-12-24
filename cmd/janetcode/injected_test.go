package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// reader reads web/a.txt when asked to "read", and otherwise just
// answers, which also serves as the summary a compaction asks for.
type reader struct{ calls int }

func (*reader) Name() string { return "fake" }
func (r *reader) Stream(_ context.Context, req llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	r.calls++
	last := req.Messages[len(req.Messages)-1]
	for _, b := range last.Blocks {
		if b.Type == llm.BlockText && !b.Synthetic && b.Text == "read" && len(req.Tools) > 0 {
			call := llm.Block{Type: llm.BlockToolUse, ID: "c" + strings.Repeat("x", r.calls), Name: "read_file", Input: json.RawMessage(`{"path":"web/a.txt"}`)}
			return &llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{call}}, StopReason: llm.StopToolUse}, nil
		}
	}
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done"), StopReason: llm.StopEndTurn}, nil
}

// "Sent once" means still in the conversation: whatever drops a
// subdirectory's instructions, a scoped rule or a scoped skill from the
// history, the next touch brings it back, and only then.
func TestInjectedTextComesBackWhenTheHistoryLosesIt(t *testing.T) {
	d, sess := buildTestDeps(t)
	for name, body := range map[string]string{
		filepath.Join(d.cwd, "web", "AGENTS.md"):                  "NESTED-BODY",
		filepath.Join(d.cwd, "web", "a.txt"):                      "alpha\n",
		filepath.Join(d.cfgDir, "rules", "web.md"):                "---\npaths: web/**\n---\nRULE-BODY",
		filepath.Join(d.cfgDir, "skills", "webskill", "SKILL.md"): "---\nname: webskill\ndescription: zzz\npaths: web/**\n---\nSKILL-BODY",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := newAgentBuilder(d, sess, nil)
	for _, step := range b.buildSteps() {
		if err := step.fn(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
	ag := b.ag
	ag.Provider = &reader{}
	ag.AutoApprove = true
	say := func(text string) {
		t.Helper()
		if err := ag.Run(context.Background(), text, func(agent.Event) {}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		t.Helper()
		all, _ := json.Marshal(ag.Messages)
		for _, want := range []string{"[project instructions: web/AGENTS.md", "[project rule: web", "[skill: webskill"} {
			if n := strings.Count(string(all), want); n != 1 {
				t.Errorf("%s: %s is in the conversation %d times, want 1", when, want, n)
			}
		}
	}

	say("read")
	say("read")
	check("read twice")

	// /new and /clear open another session.
	next, err := session.New(t.TempDir(), d.cwd, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.OpenSession(next, nil); err != nil {
		t.Fatal(err)
	}
	say("read")
	check("after a new session")

	// A rewind that keeps the message carrying the text sends nothing
	// again; one that drops it does.
	say("hello")
	if _, err := ag.RewindBeforeUser(2); err != nil {
		t.Fatal(err)
	}
	say("read")
	check("after a rewind that kept it")
	if _, err := ag.RewindBeforeUser(1); err != nil {
		t.Fatal(err)
	}
	say("read")
	check("after a rewind that dropped it")

	for range 6 {
		say("filler " + strings.Repeat("long words to summarise ", 400))
	}
	if err := ag.CompactManual(context.Background(), func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	if all, _ := json.Marshal(ag.Messages); strings.Contains(string(all), "[project instructions:") {
		t.Fatal("the compaction kept the text; the test needs a longer history")
	}
	say("read")
	check("after a compaction")
}
