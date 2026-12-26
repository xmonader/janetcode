package webui

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

// Steering text runs no command, so "!" must not send it past the choice.
func TestSteeringWithASecretSendsWhatWasChosen(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	e := newCtlEnv(t, time.Minute)
	e.prov.hold()
	e.prompt("owner", "first")
	code, out, _ := e.call("owner", "POST", "/api/steer", `{"text":"!note `+heldKey+`","secrets":"redact"}`)
	if code != http.StatusOK {
		t.Fatal(code, out)
	}
	e.prov.open()
	waitFor(t, func() bool { running, _ := e.s.busyQueued(); return !running })
	e.prompt("owner", "after")
	said := func() string {
		e.prov.mu.Lock()
		defer e.prov.mu.Unlock()
		return strings.Join(e.prov.seen, "\n")
	}
	waitFor(t, func() bool { return strings.Contains(said(), "!note") })
	if strings.Contains(said(), heldKey) {
		t.Fatal("the model got the value")
	}
}
