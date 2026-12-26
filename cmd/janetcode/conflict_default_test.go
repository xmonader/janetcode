package main

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/prompt"
)

// The CONFLICT: rule sits with the standing rules, above the environment
// and any appended text.
func TestConflictRuleSitsWithTheRules(t *testing.T) {
	sys := withConflictRule("rules\n" + prompt.EnvironmentHeading + "- Date: x\n\nAnswer in French.")
	i, j := strings.Index(sys, agent.ConflictPrompt), strings.Index(sys, prompt.EnvironmentHeading)
	if i < 0 || i > j || !strings.HasSuffix(sys, "Answer in French.") {
		t.Fatalf("rule misplaced:\n%s", sys)
	}
}
