package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
)

// An isolated firing sends its prompt to a fresh subagent, without the
// conversation, and adds nothing to it.
func TestIsolatedLoopFiringStaysOutOfTheConversation(t *testing.T) {
	say := func(s string) *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, s), StopReason: llm.StopEndTurn}
	}
	h := newHarness(t, say("noted"), say("build is green"))
	attachTask(h)
	h.m.opts.Agent.Cron = agent.NewCron()
	defer h.m.opts.Agent.Cron.Close()
	h.keys("remember the aardvark")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })

	h.typed("/loop --isolated 1h check the build")
	h.enter()
	jobs := h.m.opts.Agent.Cron.List()
	if len(jobs) != 1 || !jobs[0].Isolated || jobs[0].Prompt != "check the build" || !strings.Contains(jobs[0].Line(), "[isolated]") {
		t.Fatalf("jobs = %+v", jobs)
	}
	specs := h.m.opts.Agent.Cron.Specs()
	restored := agent.NewCron()
	defer restored.Close()
	if err := restored.Restore(specs); err != nil || !restored.Isolated(jobs[0].ID) {
		t.Fatalf("not restored as isolated: %v %+v", err, restored.List())
	}

	before := len(h.m.opts.Agent.MessagesSnapshot())
	h.update(cronFireMsg{id: jobs[0].ID, prompt: jobs[0].Prompt, isolated: true})
	h.pump(func() bool { return strings.Contains(plain(h.m.View()), "build is green") })
	if h.m.turn.running || len(h.m.opts.Agent.MessagesSnapshot()) != before {
		t.Fatalf("the firing joined the conversation: %v", h.m.opts.Agent.MessagesSnapshot())
	}
	reqs := h.m.opts.Agent.Provider.(*scripted).reqs()
	sent := fmt.Sprint(reqs[len(reqs)-1].Messages)
	if !strings.Contains(sent, "check the build") || strings.Contains(sent, "aardvark") {
		t.Fatalf("subagent was sent %s", sent)
	}
}
