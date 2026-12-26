package webui

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

func postRaw(t *testing.T, url, body string) (int, string) {
	t.Helper()
	res, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// A paste that begins like a command is a prompt, and reaches the model as
// it was.
func TestPlainPromptIsNeverACommand(t *testing.T) {
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	for _, text := range []string{"/clear", "!echo hi"} {
		ts, ag := testApp(t, ok)
		code, out := postRaw(t, ts.URL+"/api/prompt", `{"text":"`+text+`","plain":true}`)
		if code != http.StatusOK {
			t.Fatal(code, out)
		}
		waitFor(t, func() bool { return strings.Contains(sent(ag), text) })
		ts.Close()
	}
}

// With "!" from a paste there is no shell line, so the message is held and
// redacted like any other.
func TestPlainPromptWithASecretIsHeldAsAPrompt(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	ts, ag := testApp(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn})
	defer ts.Close()
	body := `{"text":"!echo ` + heldKey + `","plain":true`
	code, out := postRaw(t, ts.URL+"/api/prompt", body+`}`)
	if code != http.StatusPreconditionRequired || !strings.Contains(out, `"shell":false`) {
		t.Fatal(code, out)
	}
	if code, out = postRaw(t, ts.URL+"/api/prompt", body+`,"secrets":"redact"}`); code != http.StatusOK {
		t.Fatal(code, out)
	}
	waitFor(t, func() bool { return strings.Contains(sent(ag), "!echo [redacted]") })
}

func TestMessageOverTheLimitSaysSo(t *testing.T) {
	ts, _ := testApp(t)
	defer ts.Close()
	code, out := postRaw(t, ts.URL+"/api/prompt", `{"text":"`+strings.Repeat("a", 1<<20)+`"}`)
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(out, "over 1 MiB") {
		t.Fatal(code, out)
	}
}

func TestQueuedPlainPromptCanBeEdited(t *testing.T) {
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	if code, out, _ := e.call("owner", "POST", "/api/prompt", `{"text":"/etc/hosts\nsays","plain":true}`); code != http.StatusOK {
		t.Fatal(code, out)
	}
	q := e.queue()
	if len(q) != 1 || !q[0].Editable {
		t.Fatalf("queue = %+v", q)
	}
	if code, out := e.queueDo("owner", q[0].ID, "edit"); code != http.StatusOK || !strings.Contains(out, `/etc/hosts\nsays`) {
		t.Fatal(code, out)
	}
	e.prov.open()
}
