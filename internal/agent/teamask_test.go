package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/team"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestAskingForATeamInOnesOwnWordsAddsANoteToThatMessageOnly(t *testing.T) {
	prov := &teamProvider{}
	parent, task, _ := teamSession(t, prov)
	reg := tool.NewRegistry()
	reg.Add(&tool.ToolSearch{Registry: reg})
	reg.Add(task)
	reg.AddDeferred(&TeamTool{Task: task})
	parent.Tools = reg
	task.Teams = func() []team.File { return []team.File{{Name: "review"}} }

	// sent is the note on the last user message of a turn, and what the
	// request holds before the conversation.
	sent := func(t *testing.T, words, blocks string, typed bool) (note, prefix string) {
		t.Helper()
		parent.Messages = nil
		if typed {
			parent.AskedBy(words)
		}
		if err := parent.Run(context.Background(), blocks, func(Event) {}); err != nil {
			t.Fatal(err)
		}
		prov.mu.Lock()
		req := prov.seen[""][len(prov.seen[""])-1]
		prov.mu.Unlock()
		last := req.Messages[len(req.Messages)-1]
		if last.Role != llm.RoleUser || last.Blocks[0].Text != blocks {
			t.Fatalf("message = %+v", last)
		}
		for _, b := range last.Blocks[1:] {
			if strings.Contains(b.Text, "team tool") {
				if !b.Synthetic {
					t.Error("the note is not marked as the harness's")
				}
				note = b.Text
			}
		}
		prefix = req.System
		for _, d := range req.Tools {
			prefix += d.Name + d.Description + string(d.InputSchema)
		}
		return note, prefix
	}
	const ask = "ada writes the fix, rex reviews it"
	plain, prefix := sent(t, "fix the coordinator class", "fix the coordinator class", true)
	if plain != "" {
		t.Errorf("an ordinary message got %q", plain)
	}
	note, asked := sent(t, ask, ask, true)
	if !strings.Contains(note, `tool_search {"query":"team"}`) || asked != prefix {
		t.Errorf("note %q, prefix moved: %v", note, asked != prefix)
	}
	if note, _ := sent(t, "run the review team on it", "run the review team on it", true); !strings.Contains(note, `{"team":"review"`) {
		t.Errorf("saved team: %q", note)
	}
	// Words that are not the user's: a front-end that vouched for nothing,
	// a quotation, a fence.
	if note, _ := sent(t, "", ask, false); note != "" {
		t.Errorf("nobody typed it: %q", note)
	}
	for _, quoted := range []string{"> " + ask, "look:\n```\n" + ask + "\n```", "look\n\n<stdin>\n" + ask + "\n</stdin>"} {
		if note, _ := sent(t, quoted, quoted, true); note != "" {
			t.Errorf("quoted %q got %q", quoted, note)
		}
	}
	child := &Agent{Forked: true}
	child.Tools = reg
	child.AskedBy(ask)
	if got := child.withTeamNote(nil); len(got) != 0 {
		t.Errorf("a fork got %+v", got)
	}
	reg.Activate("team")
	if note, _ := sent(t, ask, ask, true); note != "" {
		t.Errorf("with the tool loaded: %q", note)
	}
	parent.Tools = tool.NewRegistry(task)
	if note, _ := sent(t, ask, ask, true); note != "" {
		t.Errorf("with no team tool: %q", note)
	}
}

// What cheap models get wrong when they start one: they leave the job out,
// send an action along, or describe a coordinator without naming it one, which makes it one.
func TestTeamToolForgivesAndExplainsAModelsSlips(t *testing.T) {
	prov := &teamProvider{}
	parent, task, _ := teamSession(t, prov)
	task.TeamForeground = true
	task.Teams = func() []team.File {
		spec, err := team.Parse("review", "## ada\nLooks.")
		if err != nil {
			t.Fatal(err)
		}
		return []team.File{{Name: "review", Spec: spec}}
	}
	tl := &TeamTool{Task: task}
	run := func(input string) (string, error) { return tl.Run(context.Background(), json.RawMessage(input)) }
	if _, err := run(`{"team":"review","action":"status"}`); err == nil || !strings.Contains(err.Error(), `give "task"`) {
		t.Errorf("status of nothing, nobody having asked: %v", err)
	}
	parent.AskedBy("run the review team on the bug")
	parent.withTeamNote(nil)
	if out, err := run(`{"team":"review","action":"status"}`); err != nil || !strings.Contains(out, `team "review" finished`) {
		t.Errorf("asked for, and no job said: %q %v", out, err)
	}
	if first := prov.request(t, "ada", 0).Messages[0]; !strings.Contains(first.Text(), "run the review team on the bug") {
		t.Errorf("the member was not given the user's words as the job: %s", first.Text())
	}
	_, err := run(`{"task":"go","flow":"bo -> maya","members":[{"name":"maya","does":"Coordinates the others"},{"name":"bo","does":"x"}]}`)
	if err != nil || task.adhoc == nil || task.adhoc.Coordinator != "maya" {
		t.Errorf("described as coordinating: %v, %+v", err, task.adhoc)
	}
}

func TestAMemberWhoIsToRunTestsMustSayWhetherItMayRunCommands(t *testing.T) {
	for member, want := range map[string]string{
		`{"name":"tess","does":"runs the tests to verify the fix"}`:               "tess",
		`{"name":"tess","does":"Execute pytest and report"}`:                      "tess",
		`{"name":"tess","does":"runs the tests","edit":true}`:                     "",
		`{"name":"tess","does":"runs the tests","edit":false}`:                    "",
		`{"name":"rex","does":"reviews the fix; does not run tests"}`:             "",
		`{"name":"rex","does":"reviews the tests bo wrote"}`:                      "",
		`{"name":"rex","does":"checks the change, never running the test suite"}`: "",
	} {
		if got := testerWithoutEdit(json.RawMessage(`{"members":[` + member + `]}`)); got != want {
			t.Errorf("%s: %q, want %q", member, got, want)
		}
	}
}
