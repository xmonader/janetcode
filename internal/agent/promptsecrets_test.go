package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

func TestPromptSecretsReplaceEveryRouteToTheModel(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	key := "ghp_" + strings.Repeat("q7R5", 9)
	a, _ := newAgent(t, &fake{responses: []*llm.Response{{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}}}, nil)
	a.PromptSecrets.Decide(secret.Confident(key), SecretRedacted)

	if err := a.Run(context.Background(), "prompt "+key, nil); err != nil {
		t.Fatal(err)
	}
	a.AddContext("command output " + key)
	a.Steer("steer " + key)
	a.deliverSteering(context.Background(), func(Event) {})

	var all strings.Builder
	for _, m := range a.MessagesSnapshot() {
		for _, b := range m.Blocks {
			all.WriteString(b.Text + "\n")
		}
	}
	got := all.String()
	for _, want := range []string{"prompt [redacted]", "command output [redacted]", "steer [redacted]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, key) {
		t.Errorf("the value got through: %q", got)
	}

	// Choosing to send it as is later undoes the choice.
	a.PromptSecrets.Decide(secret.Confident(key), SecretAsIs)
	if a.PromptSecrets.Apply(key) != key {
		t.Error("send as is was not honoured")
	}
}

func TestSecretByReferenceKeepsOtherValues(t *testing.T) {
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	one, two := "ghp_"+strings.Repeat("a1B2", 9), "ghp_"+strings.Repeat("c3D4", 9)
	var p PromptSecrets
	for _, v := range []string{one, two, one} {
		p.Decide([]secret.Finding{{Kind: "a GitHub token", Name: "GITHUB_TOKEN", Value: v}}, SecretByReference)
	}
	want := []string{"JANETCODE_SECRET_GITHUB_TOKEN=" + one, "JANETCODE_SECRET_GITHUB_TOKEN_2=" + two}
	if got := shell.SessionSecrets(); !slices.Equal(got, want) {
		t.Fatalf("session secrets = %q", got)
	}
	if got := p.Apply(one + " " + two); got != "$JANETCODE_SECRET_GITHUB_TOKEN $JANETCODE_SECRET_GITHUB_TOKEN_2" {
		t.Fatalf("Apply = %q", got)
	}
	if got, _ := secret.Redact("printed " + two); strings.Contains(got, two) {
		t.Fatal("output holding a kept value is not redacted")
	}
}
