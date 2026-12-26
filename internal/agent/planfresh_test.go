package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/plan"
)

func TestApproveFreshHandsOverThePlanItself(t *testing.T) {
	a, root := planAgent(t, &fake{})
	if _, err := plan.Write(root, "## Plan\n1. rename Parser to Parse"); err != nil {
		t.Fatal(err)
	}
	a.PlanCommand("comment 2 never sent", false)
	res, err := a.PlanCommand("approve  Fresh", false)
	if err != nil || res.Error != "" {
		t.Fatalf("approve fresh → %q %v", res.Error, err)
	}
	if !res.Fresh || a.Settings().PlanMode {
		t.Fatalf("fresh = %v plan mode = %v", res.Fresh, a.Settings().PlanMode)
	}
	for _, want := range []string{"1. rename Parser to Parse", plan.Name, PlanApprovedPrompt} {
		if !strings.Contains(res.Handover, want) {
			t.Errorf("the first message lacks %q:\n%s", want, res.Handover)
		}
	}
	if notes := strings.Join(res.Notes, "\n"); !strings.Contains(notes, "1 unsent comment(s) dropped") {
		t.Errorf("notes = %q", notes)
	}
}

func TestApproveFreshFollowedByTextIsStillARequest(t *testing.T) {
	a, _ := planAgent(t, &fake{})
	res, err := a.PlanCommand("approve fresh water handling", false)
	if err != nil || res.Fresh || res.Handover != "approve fresh water handling" {
		t.Fatalf("res = %+v err = %v", res, err)
	}
}

func TestApproveFreshRefuses(t *testing.T) {
	a, root := planAgent(t, &fake{})
	res, _ := a.PlanCommand("approve fresh", false)
	if !strings.Contains(res.Error, "no plan to carry out") || res.Fresh || !a.Settings().PlanMode {
		t.Fatalf("no plan file: %+v", res)
	}
	plan.Write(root, "## Plan\n1. rename it")
	res, _ = a.PlanCommand("approve fresh", true)
	if !strings.Contains(res.Error, "wait for the turn") || res.Fresh || !a.Settings().PlanMode {
		t.Fatalf("turn running: %+v", res)
	}
}

func TestTheFreshPlanPromptIsBounded(t *testing.T) {
	a, _ := planAgent(t, &fake{})
	got := a.freshPlanPrompt("## Plan\n" + strings.Repeat("step\n", planfileMaxBytes))
	if len(got) > planfileMaxBytes+1000 || !strings.Contains(got, "plan cut") {
		t.Fatalf("%d bytes", len(got))
	}
}

// The new session starts its own totals, but the ceiling is the run's.
func TestKeepSpendKeepsTheCostCeilingCounting(t *testing.T) {
	f := &fake{responses: []*llm.Response{{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn,
		Usage: llm.Usage{InputTokens: 10, CostUSD: 0.8}}}}
	a, _ := newAgent(t, f, nil)
	a.SetMaxCost(1)
	_, emit := collect()
	if err := a.Run(context.Background(), "go", emit); err != nil {
		t.Fatal(err)
	}
	a.KeepSpend(func() bool { a.SetLog(nil); a.restoreUsage(nil); return true })
	a.addUsage(a.Model, llm.Usage{InputTokens: 10, CostUSD: 0.3})
	if spent, over := a.overBudget(); !over {
		t.Fatalf("ceiling forgot the spend: %v", spent)
	}
}
