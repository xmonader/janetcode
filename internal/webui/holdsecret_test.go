package webui

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

var heldKey = "ghp_" + strings.Repeat("z9Y8", 9)

func postChoice(t *testing.T, url string, body map[string]string) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := http.Post(url, "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func sent(ag *agent.Agent) string {
	var sb strings.Builder
	for _, msg := range ag.MessagesSnapshot() {
		for _, b := range msg.Blocks {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func TestPromptWithASecretIsHeld(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	for _, c := range []struct{ path, text string }{
		{"/api/prompt", "use " + heldKey},
		{"/api/prompt", "line\n\nanother " + heldKey + "\n"},
		{"/api/prompt", "/plan rotate " + heldKey},
		{"/api/command", "/plan rotate " + heldKey},
		{"/api/prompt", "!echo " + heldKey},
		{"/api/prompt", "read @notes.txt"},
	} {
		ts, ag := testApp(t, ok)
		if err := os.WriteFile(filepath.Join(ag.Root, "notes.txt"), []byte("key "+heldKey), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := postChoice(t, ts.URL+c.path, map[string]string{"text": c.text})
		if code != http.StatusPreconditionRequired || out["held"] != "a GitHub token" {
			t.Fatalf("%s %q: %d %v", c.path, c.text, code, out)
		}
		if b, _ := json.Marshal(out); strings.Contains(string(b), heldKey) {
			t.Fatal("the refusal holds the value")
		}
		if got := sent(ag); got != "" {
			t.Fatalf("%q reached the history: %q", c.text, got)
		}
		if code, _ := postChoice(t, ts.URL+c.path, map[string]string{"text": c.text, "secrets": "yes"}); code != http.StatusBadRequest {
			t.Fatalf("an unknown choice got %d", code)
		}
		ts.Close()
	}
}

func TestPromptWithASecretSentAsChosen(t *testing.T) {
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	for choice, want := range map[string]string{
		"reference": "key $JANETCODE_SECRET_GITHUB_TOKEN",
		"redact":    "key [redacted]",
		"send":      "key " + heldKey,
	} {
		t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
		ts, ag := testApp(t, ok)
		if err := os.WriteFile(filepath.Join(ag.Root, "notes.txt"), []byte("key "+heldKey), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out := postChoice(t, ts.URL+"/api/prompt", map[string]string{"text": "key " + heldKey + " and @notes.txt", "secrets": choice})
		if code != http.StatusOK {
			t.Fatal(code, out)
		}
		waitTurnDone(t, ts)
		got := sent(ag)
		// Both the typed line and the attached file.
		if n := strings.Count(got, want); n != 2 {
			t.Fatalf("%s: %q appears %d times in %q", choice, want, n, got)
		}
		if safe, _ := out["text"].(string); safe == "" || (choice != "send") == strings.Contains(safe, heldKey) {
			t.Fatalf("%s: history text = %q", choice, out["text"])
		}
		ts.Close()
		secret.Forget()
		shell.ClearSessionSecrets()
	}
}

func TestSteerWithASecretIsHeld(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	if code, out := e.prompt("owner", "first"); code != http.StatusOK {
		t.Fatal(code, out)
	}
	b, _ := json.Marshal(map[string]string{"text": "use " + heldKey})
	code, out, _ := e.call("owner", "POST", "/api/steer", string(b))
	if code != http.StatusPreconditionRequired || strings.Contains(out, heldKey) {
		t.Fatal(code, out)
	}
	code, out, _ = e.call("owner", "POST", "/api/prompt", string(b))
	if code != http.StatusPreconditionRequired || len(e.queue()) != 0 {
		t.Fatal("queued without asking", code, out, e.queue())
	}
	b, _ = json.Marshal(map[string]string{"text": "use " + heldKey, "secrets": "redact"})
	if code, out, _ = e.call("owner", "POST", "/api/prompt", string(b)); code != http.StatusOK {
		t.Fatal(code, out)
	}
	if q := queueTexts(e.queue()); len(q) != 1 || q[0] != "use [redacted]" {
		t.Fatalf("queue = %q", q)
	}
}
