package webui

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestModelSwitchSaysTheCacheCost(t *testing.T) {
	ag := &agent.Agent{Provider: &scripted{responses: []*llm.Response{{
		Message: llm.TextMessage(llm.RoleAssistant, "done"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 10_000, CacheReadTokens: 70_000},
	}}}, Tools: tool.NewRegistry(), Model: "m"}
	if err := ag.Run(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	s := newServer(context.Background(), Options{Agent: ag, Provider: "fake", Cwd: t.TempDir(), Version: "test"})
	for _, cmd := range []string{"/model other", "/model other"} {
		if err := s.runCommand(cmd); err != nil {
			t.Fatal(err)
		}
	}
	said := 0
	for _, n := range s.noticeTexts() {
		if strings.Contains(n, "re-sends about") {
			said++
		}
	}
	if said != 1 {
		t.Fatalf("said %d times: %q", said, s.noticeTexts())
	}
}
