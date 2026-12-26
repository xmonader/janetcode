package sdk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/sdk"
)

// TestMain lets the test binary stand in for janetcode --acp when
// SDK_FAKE_ACP is set: a scripted agent whose stream a real model cannot
// be made to produce on demand.
func TestMain(m *testing.M) {
	if os.Getenv("SDK_FAKE_ACP") == "1" {
		fakeACP()
		os.Exit(0)
	}
	code := m.Run()
	if binDir != "" {
		_ = os.RemoveAll(binDir) // 60 MB a run
	}
	os.Exit(code)
}

func fakeACP() {
	in := bufio.NewScanner(os.Stdin)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	}
	update := func(u map[string]any) {
		send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s1", "update": u}})
	}
	notice := map[string]any{"janetcode": map[string]any{"notice": true}}
	discard := map[string]any{"janetcode": map[string]any{"notice": true, "discard": true}}
	var held json.RawMessage // the id of a prompt that waits for its cancel
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		switch m.Method {
		case "initialize":
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": 1, "agentInfo": map[string]any{"name": "janetcode", "version": "fake"}}})
		case "session/new":
			id := "s1"
			if os.Getenv("SDK_FAKE_ACP_EMPTY_SESSION") == "1" {
				id = ""
			}
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"sessionId": id}})
		case "session/load":
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
		case "session/cancel":
			// As janetcode does: it ends the prompts read before it.
			if held != nil {
				send(map[string]any{"jsonrpc": "2.0", "id": held, "result": map[string]any{"stopReason": "cancelled"}})
				held = nil
			}
		case "session/prompt":
			if log := os.Getenv("SDK_FAKE_ACP_HOLD"); log != "" {
				f, _ := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
				f.WriteString("prompt\n")
				f.Close()
				held = m.ID
				continue
			}
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg-1", "content": map[string]any{"type": "text", "text": "Hello wor"}})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "\n_(cut off, resent)_\n"}, "_meta": discard})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "msg-2", "content": map[string]any{"type": "text", "text": "Hello world."}})
			update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "\n_memory recalled: x_\n"}, "_meta": notice})
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"stopReason": "end_turn", "_meta": map[string]any{"janetcode": map[string]any{"verdict": "✓ ok", "usage": map[string]any{"inputTokens": 3}}}}})
		}
	}
}

// A notice is the harness speaking and is not in the answer; a stream
// cut off and resent leaves only the resent text.
func TestNoticesAndDiscardsStayOutOfTheAnswer(t *testing.T) {
	var notices []string
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := sdk.Run(ctx, sdk.Options{Binary: os.Args[0], Dir: t.TempDir(), Env: []string{"SDK_FAKE_ACP=1"},
		OnEvent: func(e sdk.Event) {
			if e.Kind == sdk.EventNotice {
				notices = append(notices, e.Text)
			}
		}}, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Hello world." {
		t.Fatalf("text = %q", res.Text)
	}
	if res.Verdict != "✓ ok" || res.Usage.InputTokens != 3 {
		t.Fatalf("result = %+v", res)
	}
	if len(notices) != 2 || !strings.Contains(notices[1], "memory recalled") {
		t.Fatalf("notices = %q", notices)
	}
}

// heldSession is a session whose turns end only when they are cancelled.
// prompts counts the prompts that reached the agent.
func heldSession(t *testing.T) (ctx context.Context, s *sdk.Session, prompts func() int) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "prompts")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	c, err := sdk.Start(ctx, sdk.Options{Binary: os.Args[0], Dir: t.TempDir(), Env: []string{"SDK_FAKE_ACP=1", "SDK_FAKE_ACP_HOLD=" + log}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if s, err = c.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, s, func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "prompt")
	}
}

// promptIn sends a prompt and gives up on it after a while: a cancel that
// did not reach the turn leaves it running for good.
func promptIn(t *testing.T, ctx context.Context, s *sdk.Session) *sdk.Result {
	t.Helper()
	type answer struct {
		res *sdk.Result
		err error
	}
	done := make(chan answer, 1)
	go func() {
		res, err := s.Prompt(ctx, "hi")
		done <- answer{res, err}
	}()
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatal(a.err)
		}
		return a.res
	case <-time.After(10 * time.Second):
		t.Fatal("the turn is still running although its context is over")
		return nil
	}
}

// The cancel of a prompt whose context was already over could be sent
// before the prompt, where it cancels nothing, and the whole turn ran.
func TestPromptWithAContextAlreadyOverRunsNoTurn(t *testing.T) {
	ctx, s, prompts := heldSession(t)
	over, cancel := context.WithCancel(ctx)
	cancel()
	for range 20 {
		if res := promptIn(t, over, s); res.StopReason != "cancelled" || res.SessionID != s.ID {
			t.Fatalf("result = %+v", res)
		}
	}
	if n := prompts(); n != 0 {
		t.Fatalf("%d prompts were sent", n)
	}
}

// A context that ends as the prompt is being sent cancels it: the cancel
// always goes out behind the prompt.
func TestCancelWhileThePromptIsSentReachesTheTurn(t *testing.T) {
	ctx, s, prompts := heldSession(t)
	for i := range 200 {
		short, cancel := context.WithCancel(ctx)
		time.AfterFunc(time.Duration(i)*5*time.Microsecond, cancel)
		if res := promptIn(t, short, s); res.StopReason != "cancelled" {
			t.Fatalf("result = %+v", res)
		}
		cancel()
	}
	if prompts() == 0 {
		t.Fatal("no prompt was sent: the contexts ended too early for this to test anything")
	}
}
