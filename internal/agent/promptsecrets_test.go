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

// An MCP server's token belongs in the entry the command writes: it is not
// asked about, and stays out of what is written down of the command.
func TestSetupCommandsAreNotAskedAbout(t *testing.T) {
	key := "ghp_" + strings.Repeat("z9Y8", 9)
	var p PromptSecrets
	for _, line := range []string{"/mcp add gh npx server --token " + key, "/MCP add gh https://x.test?t=" + key, "/config x=" + key, "!!curl -H t:" + key, "! !echo " + key} {
		if found := FindSecrets(t.TempDir(), line, true); len(found) != 0 {
			t.Errorf("%.12s…: asked about %s", line, secret.Kinds(found))
		}
		if w := p.Written(line); strings.Contains(w, key) || !strings.Contains(w, secret.Placeholder) {
			t.Errorf("%.12s… is written down with its key", line)
		}
		if p.Apply(line) != line {
			t.Errorf("%.12s…: the command itself was changed", line)
		}
	}
	if len(FindSecrets(t.TempDir(), "/btw what is "+key, true)) == 0 {
		t.Error("a command that asks the model was not held")
	}
}
