package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/tool"
)

const keepThis = "keep the migration order and the failing test names"

func focusAgent(f *fake) *Agent {
	return &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m", Messages: []llm.Message{
		llm.TextMessage(llm.RoleUser, strings.Repeat("please investigate the flaky test suite in detail ", 80)),
		llm.TextMessage(llm.RoleAssistant, "working"),
		llm.TextMessage(llm.RoleUser, "and then?"),
		llm.TextMessage(llm.RoleAssistant, "done"),
	}}
}

func summaryAsk(r llm.Request) string { return r.Messages[len(r.Messages)-1].Text() }

// The focus changes the end of the summary request and nothing before it, so
// the cached prefix is the plain compaction's; and it is not left behind.
func TestFocusOnlyExtendsTheSummaryInstruction(t *testing.T) {
	answer := `{"goal":"g","decisions":[],"ruled_out":[],"facts":["migrations run 003, 001, 002"],"open":[],"next":[]}`
	plainF := &fake{responses: []*llm.Response{text(answer)}}
	if err := focusAgent(plainF).ForceCompact(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	f := &fake{responses: []*llm.Response{text(answer)}}
	a := focusAgent(f)
	if err := a.FocusCompact(context.Background(), keepThis, nil); err != nil {
		t.Fatal(err)
	}
	p, r := plainF.requests[0], f.requests[0]
	if p.System != r.System || len(p.Messages) != len(r.Messages) || p.Schema != r.Schema {
		t.Fatal("the focus moved the prefix")
	}
	for i := range p.Messages[:len(p.Messages)-1] {
		if !sameMessage(p.Messages[i], r.Messages[i]) {
			t.Fatalf("message %d differs", i)
		}
	}
	got, base := summaryAsk(r), summaryAsk(p)
	added := focusInstruction(keepThis)
	if !strings.Contains(got, added) || strings.Replace(got, added, "", 1) != base {
		t.Fatalf("instruction is not the plain one plus the focus:\n%s", got)
	}
	if strings.Contains(base, "keep, in particular") {
		t.Fatal("a plain compaction mentions a focus")
	}
	for _, m := range a.Messages {
		if strings.Contains(m.Text(), keepThis) {
			t.Fatalf("the focus is in the history: %s", m.Text())
		}
	}
	if len(a.working.Asks) > 0 && strings.Contains(strings.Join(a.working.Asks, "\n"), keepThis) {
		t.Fatal("the focus was recorded as a user request")
	}
}

// What the focus asks for has a place in the record: one entry may hold a
// long list, and the cap on entries cuts from the end.
func TestFocusedMaterialSurvivesTheRecord(t *testing.T) {
	var names []string
	for i := 0; i < 60; i++ {
		names = append(names, fmt.Sprintf("TestMigration_case_%02d", i))
	}
	facts := []string{"failing tests: " + strings.Join(names, ", ")}
	for i := 0; i < maxItems+3; i++ {
		facts = append(facts, fmt.Sprintf("other fact %d", i))
	}
	answer, _ := json.Marshal(map[string]any{"goal": "fix migrations", "facts": facts, "next": []string{"run 003 then 001"}, "open": []string{"why 002 hangs"}})
	a := focusAgent(&fake{responses: []*llm.Response{text(string(answer))}})
	if err := a.FocusCompact(context.Background(), keepThis, nil); err != nil {
		t.Fatal(err)
	}
	note := a.Messages[0].Text()
	for _, want := range append(names, "fix migrations", "run 003 then 001", "why 002 hangs") {
		if !strings.Contains(note, want) {
			t.Fatalf("note lost %q:\n%s", want, note)
		}
	}
}

// The prune shortcut, the carried record, the cooldown and the shrink skip
// all save the call; none may answer for a focus.
func TestFocusAlwaysAsksTheModel(t *testing.T) {
	f := &fake{responses: []*llm.Response{text(`{"facts":["x"]}`)}}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
	a.CompactAt = 1_000_000 // pruning alone would be "enough"
	a.summaryFailedAt = time.Now()
	a.working.Decisions = []string{"d"}
	a.working.Next = []string{"n"}
	a.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, "[Context was compacted.]")}
	for i := 0; i < 12; i++ {
		a.Messages = append(a.Messages,
			llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: fmt.Sprintf("e%d", i), Name: "edit_file", Input: json.RawMessage(`{"path":"f.go"}`)}}},
			llm.ToolResultMessage(llm.ToolResult(fmt.Sprintf("e%d", i), strings.Repeat("edited ok\n", 40), false)))
	}
	if err := a.FocusCompact(context.Background(), keepThis, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 1 {
		t.Fatalf("summary requests = %d", len(f.requests))
	}
}

func TestFocusWithNothingToCompact(t *testing.T) {
	f := &fake{}
	a := &Agent{Provider: f, Tools: tool.NewRegistry(), Model: "m"}
	if err := a.FocusCompact(context.Background(), keepThis, nil); !errors.Is(err, ErrNothingToCompact) || len(f.requests) != 0 {
		t.Fatalf("err %v, %d requests", err, len(f.requests))
	}
}

func TestFocusIsCutAndSaidSo(t *testing.T) {
	f := &fake{responses: []*llm.Response{text(`{"facts":["x"]}`)}}
	var notes []string
	err := focusAgent(f).FocusCompact(context.Background(), strings.Repeat("é", maxCompactFocus+50)+"TAIL", func(e Event) {
		if e.Kind == EvNotice {
			notes = append(notes, e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	got := summaryAsk(f.requests[0])
	if strings.Contains(got, "TAIL") || !utf8.ValidString(got) || strings.Count(got, "é") != maxCompactFocus {
		t.Fatalf("not cut: %d", strings.Count(got, "é"))
	}
	if !strings.Contains(strings.Join(notes, "\n"), "cut to its first 1000") {
		t.Fatalf("notes = %v", notes)
	}
}

// A value the user chose to keep back is not sent in a focus either.
func TestFocusKeepsBackASecret(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	key := "ghp_" + strings.Repeat("z9Y8", 9)
	f := &fake{responses: []*llm.Response{text(`{"facts":["x"]}`)}}
	a := focusAgent(f)
	a.PromptSecrets.Decide(secret.Confident("use "+key), SecretRedacted)
	if err := a.FocusCompact(context.Background(), "keep the use of "+key, nil); err != nil {
		t.Fatal(err)
	}
	if got := summaryAsk(f.requests[0]); strings.Contains(got, key) || !strings.Contains(got, secret.Placeholder) {
		t.Fatalf("sent %q", got)
	}
}

func TestFocusReachesThePreCompactHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hook")
	}
	f := &fake{responses: []*llm.Response{text(`{"facts":["x"]}`)}}
	a := focusAgent(f)
	a.Hooks = &hook.Runner{Cwd: t.TempDir(), Config: hook.Config{Hooks: hook.Hooks{
		hook.PreCompact: {{Command: `grep -q '"custom_instructions":"` + keepThis + `"' && echo saw-the-focus`}},
	}}}
	if err := a.FocusCompact(context.Background(), keepThis, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Messages[0].Text(), "saw-the-focus") {
		t.Fatalf("hook did not get the focus:\n%s", a.Messages[0].Text())
	}
}
