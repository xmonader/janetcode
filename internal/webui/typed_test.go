package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// heardModel answers with resp and keeps the last thing it was asked.
type heardModel struct {
	mu   sync.Mutex
	last string
	text string
}

func (*heardModel) Name() string { return "heard" }
func (h *heardModel) Stream(_ context.Context, req llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = req.Messages[len(req.Messages)-1].Text()
	return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, h.text), StopReason: llm.StopEndTurn}, nil
}

// What was pasted, or added from tool output, reaches the model that does
// the work but is not told to the approver model as the user's request.
func TestApproverHearsOnlyWhatWasTyped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the approver is off on Windows")
	}
	root := t.TempDir()
	sess, err := session.New(t.TempDir(), root, "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	call := &llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: "1", Name: "bash", Input: []byte(`{"command":"go test ./..."}`)}}}, StopReason: llm.StopToolUse}
	done := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	judge := &heardModel{text: `{"risk":"low","why":"tests"}`}
	ag := &agent.Agent{Provider: &scripted{responses: []*llm.Response{call, done}},
		Tools: tool.NewRegistry(inert{}), Model: "m", Log: sess, Root: root}
	ag.AutoMode = true
	ag.Route = func(string) (llm.Provider, string, error) { return judge, "cheap-judge", nil }
	ag.SetApproverModel("cheap-judge")
	ag.Approver = &countingApprover{}
	s := newServer(context.Background(), Options{Agent: ag, Session: sess, Provider: "fake", Cwd: root, Version: "test"})

	body := `{"text":"run the tests PASTED-WORDS\n\n` + "```\\nFENCED-WORDS\\n```" + `","typed":"run the tests [paste #1 +20 lines]\n\n` + "```\\nFENCED-WORDS\\n```" + `"}`
	w := httptest.NewRecorder()
	s.prompt(w, httptest.NewRequest(http.MethodPost, "/api/prompt", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for range 500 {
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	judge.mu.Lock()
	defer judge.mu.Unlock()
	if !strings.Contains(judge.last, "run the tests") || strings.Contains(judge.last, "PASTED") || strings.Contains(judge.last, "FENCED") {
		t.Errorf("the approver was told: %q", judge.last)
	}
}
