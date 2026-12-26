package webui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

type oneReply struct{ text string }

func (p oneReply) Name() string { return "fake" }
func (p oneReply) Stream(context.Context, llm.Request, func(llm.Event)) (*llm.Response, error) {
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, p.text), StopReason: llm.StopEndTurn}, nil
}

func TestWebIsolatedLoopFiring(t *testing.T) {
	root := t.TempDir()
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{Provider: oneReply{"build is green"}, Tools: tool.NewRegistry(tool.ReadFile{Root: root}), Model: "m", Log: sess, Root: root, Cron: agent.NewCron()}
	defer ag.Cron.Close()
	ag.Tools.Add(&agent.Task{Parent: ag})
	s := newServer(context.Background(), Options{Agent: ag, Session: sess, Provider: "fake", Cwd: root})
	s.loop("--isolated 1h check the build")
	jobs := ag.Cron.List()
	if len(jobs) != 1 || !jobs[0].Isolated {
		t.Fatalf("jobs = %+v", jobs)
	}
	s.cronFire(jobs[0].ID, jobs[0].Prompt)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		seen := ""
		for _, e := range s.entries {
			if e.Kind == "sheet" {
				seen += e.Text
			}
		}
		s.mu.Unlock()
		if strings.Contains(seen, "build is green") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no report: %q", seen)
		}
	}
	if msgs := ag.MessagesSnapshot(); len(msgs) != 0 {
		t.Fatalf("the firing joined the conversation: %s", fmt.Sprint(msgs))
	}
}
