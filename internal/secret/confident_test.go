package secret

import (
	"strings"
	"testing"
)

// Assembled here so that no credential shape sits in the source.
var (
	ghTok  = "ghp_" + strings.Repeat("a1B2", 9)
	awsID  = "AKIA" + "Q3ZJ7K2M9PLW4T8R"
	skKey  = "sk-proj-" + strings.Repeat("Ab3d", 12)
	jwtTok = "eyJhbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiIxMjM0NSJ9" + "." + "c2lnbmF0dXJlMTIz"
	pemKey = "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEA7k", 4) + "\n-----END RSA PRIVATE KEY-----"
)

func TestConfidentFinds(t *testing.T) {
	for name, text := range map[string]string{
		"github":            "use " + ghTok + " to push",
		"aws id":            awsID,
		"openai":            "OPENAI_API_KEY=" + skKey,
		"other sk":          "sk-sp-" + strings.Repeat("9f", 16),
		"jwt":               "Cookie: s=" + jwtTok,
		"private key":       "here:\n" + pemKey,
		"private key, cut":  pemKey[:120],
		"escaped newline":   `"a\nsk-ant-` + strings.Repeat("a1B2", 8) + `"`,
		"bearer":            "curl -H 'Authorization: Bearer q9Xk2LmP7vRt4WzB8nHd'",
		"api key header":    "x-api-key: 9f8e7d6c5b4a39281706",
		"url password":      "postgres://app:Zx81qLm4@db.internal/prod",
		"aws secret":        "aws_secret_access_key = " + strings.Repeat("aB3/", 10),
		"multi-line paste":  "line one\nline two\n\ttoken: " + ghTok + "\nline four",
		"inside a sentence": "my key is " + skKey + ".",
	} {
		found := Confident(text)
		if len(found) != 1 || !strings.Contains(text, found[0].Value) || found[0].Name == "" || found[0].Kind == "" {
			t.Errorf("%s: %+v", name, found)
		}
		if len(found) > 0 && strings.Contains(Kinds(found), found[0].Value) {
			t.Errorf("%s: the warning holds the value", name)
		}
	}
}

func TestConfidentLeavesOrdinaryTextAlone(t *testing.T) {
	for _, text := range []string{
		"rename SORT_KEY=created_at and fix MONKEY_TOKEN_TEST",
		"password = config.Auth.PasswordHashVersion2Field",
		"DATABASE_PASSWORD=hunter2hunter2",
		"the task-runner-configuration-options-and-defaults-2 file",
		"class sk-skeleton-loading-placeholder-animation-2",
		"why does a file start with -----BEGIN RSA PRIVATE KEY----- ?",
		"Authorization: Bearer YOUR_TOKEN_HERE_1234567",
		"Authorization: Bearer $GITHUB_TOKEN",
		"Authorization: Basic authentication is what it uses",
		"git clone postgres://postgres:postgres@localhost/db",
		"redis://:${REDIS_PASSWORD1}@cache:6379",
		"set ANTHROPIC_API_KEY=sk-ant-xxxxxxxxxxxxxxxxxxxxxxxx",
		"AKIAIOSFODNN7EXAMPLE",
		"commit 9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c and id 123e4567-e89b-12d3-a456-426614174000",
		"go test ./internal/secret -run TestConfident",
		"the value is [redacted:3]",
	} {
		if found := Confident(text); len(found) != 0 {
			t.Errorf("%q: %s", text, Kinds(found))
		}
	}
}

func TestConfidentFindsRegisteredValuesAndEachOnce(t *testing.T) {
	t.Cleanup(Forget)
	Register("plain words no pattern knows")
	found := Confident("say plain words no pattern knows, then " + ghTok + " and " + ghTok + " and " + awsID)
	if len(found) != 3 {
		t.Fatalf("found = %+v", found)
	}
	if got, want := Kinds(found), "a GitHub token, a secret you provided earlier and an AWS access key id"; got != want {
		t.Fatalf("Kinds = %q", got)
	}
}
