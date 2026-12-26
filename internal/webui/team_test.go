package webui

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestTeamCommandAnswersOnThePage(t *testing.T) {
	ag := &agent.Agent{Model: "m", Tools: tool.NewRegistry()}
	ag.Tools.Add(&agent.Task{Parent: ag, Root: t.TempDir()})
	s := newServer(context.Background(), Options{Agent: ag, Provider: "fake", Cwd: t.TempDir()})
	for line, want := range map[string]string{
		"/team":          "no saved teams",
		"/team status":   "no team has run",
		"/team pause":    "no team has run",
		"/team show nob": "nob",
	} {
		before := len(s.entries)
		if err := s.submit(line); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range s.entries[before:] {
			got = append(got, e.Text)
		}
		if all := strings.ToLower(strings.Join(got, "\n")); !strings.Contains(all, want) {
			t.Errorf("%s: %q, want %q", line, all, want)
		}
	}
}
