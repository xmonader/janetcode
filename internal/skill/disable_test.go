package skill

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

func TestASkillTurnedOffIsNeitherListedNorAttached(t *testing.T) {
	load := func() []Skill {
		return []Skill{{Name: "release", Description: "ship a release", Body: "steps", Source: "project",
			ModelInvocable: true, UserInvocable: true, Paths: []string{"*.go"}}}
	}
	in := &Injector{}
	in.Skills = func() []Skill { return in.Filter(load()) }
	var saved []string
	save := func(l []string) error { saved = l; return nil }

	if _, err := in.Switch(in.Skills(), "off nothing", save); err == nil {
		t.Fatal("turned off a skill that does not exist")
	}
	msg, err := in.Switch(in.Skills(), "off Release", save)
	if err != nil || !strings.Contains(msg, "/reload") || !slices.Equal(saved, []string{"release"}) {
		t.Fatalf("msg %q, err %v, saved %q", msg, err, saved)
	}
	if got := IndexWithin(in.Skills(), 0); got != "" {
		t.Errorf("index still lists it: %q", got)
	}
	_, names := in.Prepare([]llm.Block{{Type: llm.BlockText, Text: "do the release"}})
	if len(names) != 0 || len(in.ForPaths([]string{"a.go"})) != 0 {
		t.Errorf("still attached: %q", names)
	}
	tool := &Tool{Skills: in.Skills}
	if _, err := tool.Run(context.Background(), []byte(`{"name":"release"}`)); err == nil {
		t.Error("the skill tool still reads it")
	}
	s := in.Skills()[0]
	if !s.UserInvocable {
		t.Error("/release no longer runs it")
	}
	if sheet := Report(in.Skills(), nil, 0, "").Sheet; !strings.Contains(sheet, " off ") {
		t.Errorf("report does not say off:\n%s", sheet)
	}

	if _, err := in.Switch(in.Skills(), "on release", save); err != nil || len(saved) != 0 {
		t.Fatalf("on: %v, saved %q", err, saved)
	}
	if got := IndexWithin(in.Skills(), 0); !strings.Contains(got, "release") {
		t.Errorf("not back in the index: %q", got)
	}
}
