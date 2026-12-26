package agent

import (
	"strings"

	"github.com/xmonader/janetcode/internal/cmdresult"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/plan"
	"github.com/xmonader/janetcode/internal/secret"
)

// This file is /plan approve fresh: the approved plan carried out in a new,
// empty session.

// planApproveFresh approves the plan and has it carried out in a new
// session, so the model that implements it does not read, and pay for,
// the conversation that wrote it. The front-end owns sessions: it starts
// one (Result.Fresh) and submits the plan as its first prompt.
func (a *Agent) planApproveFresh(running bool) (cmdresult.Result, error) {
	switch {
	case running:
		return cmdresult.Result{Error: "wait for the turn to finish, then /plan approve fresh"}, nil
	case !a.Settings().PlanMode:
		return cmdresult.Result{Error: "not in plan mode: /plan <request> writes a plan first"}, nil
	case a.Settings().Provider == nil:
		return cmdresult.Result{Error: "not connected to a provider yet: run /connect"}, nil
	}
	body, err := plan.Read(a.planRoot())
	if err != nil || strings.TrimSpace(body) == "" {
		return cmdresult.Result{Error: "no plan to carry out: " + plan.Name + " does not exist or is empty"}, nil
	}
	previous, _ := a.SessionRef()
	res, err := a.planApprove()
	if err != nil || res.Error != "" {
		return res, err
	}
	if previous != "" {
		res.Tips = append(res.Tips, "the planning session is saved · /resume "+previous+" goes back to it")
	}
	if ceiling := a.MaxCost(); ceiling > 0 {
		if spent, _, _, known := a.SessionCost(); known {
			res.Tips = append(res.Tips, "the "+llm.FormatUSDPrecise(ceiling)+" cost ceiling still counts the "+
				llm.FormatUSDPrecise(spent+a.carriedSpend())+" already spent")
		}
	}
	res.Fresh = true
	res.Handover = a.freshPlanPrompt(body)
	return res, nil
}

// freshPlanPrompt is the first message of the session that implements an
// approved plan: the plan itself, where it is kept, and the instruction
// /plan approve gives. The plan is file text, so it is bounded and has
// credentials taken out, as other file text does.
func (a *Agent) freshPlanPrompt(body string) string {
	body, _ = secret.Redact(a.PromptSecrets.Apply(body))
	if len(body) > planfileMaxBytes {
		body = strings.ToValidUTF8(body[:planfileMaxBytes], "") + "\n[... plan cut; read " + plan.Name + " for the rest]"
	}
	return "This plan is in " + plan.Name + ":\n\n" + strings.TrimSpace(body) + "\n\n" + PlanApprovedPrompt
}

// KeepSpend runs leave, which moves the agent to another session, and keeps
// what this one spent counting against the cost ceiling there: /plan
// approve fresh is one piece of work, so a new session must not hand it a
// new budget. leave reports whether it moved.
func (a *Agent) KeepSpend(leave func() bool) bool {
	spent, _, _, _ := a.SessionCost()
	spent += a.carriedSpend()
	if !leave() {
		return false
	}
	a.budgetMu.Lock()
	a.carried, a.budget = spent, nil // seeded again, with what was carried
	a.budgetMu.Unlock()
	return true
}

func (a *Agent) carriedSpend() float64 {
	a.budgetMu.Lock()
	defer a.budgetMu.Unlock()
	return a.carried
}
