package agent

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/tool"
)

func TestCompactPolicyOverridesMatchingModelsOnly(t *testing.T) {
	a := &Agent{Tools: tool.NewRegistry(), Model: "deepseek/deepseek-v4-flash", CompactPolicies: map[string]CompactPolicy{
		"deepseek*":       {Threshold: 20_000},
		"*flash*":         {Threshold: 30_000, MinFloor: 3_000, LeanContext: true},
		"deepseek*flash*": {Threshold: 25_000, MinFloor: 4_000, LeanContext: true},
	}}
	a.UpdateSettings(func(s *Settings) { s.Model = a.Model })
	if got := a.CompactThreshold(); got != 25_000 {
		t.Fatalf("threshold = %d, want the most specific glob's 25000", got)
	}
	if got := a.MinCompactAt(); got != 4_000 {
		t.Fatalf("floor = %d", got)
	}
	if !strings.Contains(a.systemPrompt(), leanContextLine) {
		t.Fatal("lean_context line missing")
	}
	// An explicit compact_at still wins.
	a.UpdateSettings(func(s *Settings) { s.CompactAt = 50_000 })
	if got := a.CompactThreshold(); got != 50_000 {
		t.Fatalf("explicit compact_at = %d", got)
	}
}

func TestCompactPolicyDefaultsChangeNothing(t *testing.T) {
	base := &Agent{Tools: tool.NewRegistry(), Model: "gpt-x"}
	base.UpdateSettings(func(s *Settings) { s.Model = "gpt-x" })
	other := &Agent{Tools: tool.NewRegistry(), Model: "gpt-x", CompactPolicies: map[string]CompactPolicy{"deepseek*": {Threshold: 1, LeanContext: true}}}
	other.UpdateSettings(func(s *Settings) { s.Model = "gpt-x" })
	if base.CompactThreshold() != other.CompactThreshold() || base.MinCompactAt() != other.MinCompactAt() || base.systemPrompt() != other.systemPrompt() {
		t.Fatal("an unmatched policy changed behaviour")
	}
	if strings.Contains(base.systemPrompt(), leanContextLine) {
		t.Fatal("lean line present without a policy")
	}
}
