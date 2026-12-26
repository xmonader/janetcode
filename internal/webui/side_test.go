package webui

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

// The web has no side conversation; it says so and points to /btw.
func TestSideCommandSaysItIsTerminalOnly(t *testing.T) {
	ag := &agent.Agent{Provider: &scripted{}, Tools: tool.NewRegistry(), Model: "m"}
	s := newServer(context.Background(), Options{Agent: ag, Cwd: t.TempDir(), Version: "test"})
	if err := s.runCommand("/side what about this?"); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, e := range s.snapshotEntries() {
		got.WriteString(e.Text + "\n")
	}
	if !strings.Contains(got.String(), "terminal only") || !strings.Contains(got.String(), "/btw") {
		t.Errorf("reply: %s", got.String())
	}
	if len(ag.Messages) != 0 {
		t.Errorf("messages: %v", ag.Messages)
	}
}
