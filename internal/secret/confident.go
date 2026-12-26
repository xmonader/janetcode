package secret

import (
	"regexp"
	"sort"
	"strings"
)

// Redact errs on the side of hiding: what it takes out of tool output costs
// little when it was not a key. A warning that holds the user's own message
// is the opposite trade, since one that fires on ordinary text is one the
// user learns to click through. Confident is the narrow reading: a vendor's
// own key shape, a private key with a body, a token in a request header or
// URL, and the values the user already gave a secret prompt. It does not
// guess from a variable's name or how random a value looks.

// Finding is one credential Confident recognised.
type Finding struct {
	Kind  string // "a GitHub token"
	Name  string // a variable name for it, GITHUB_TOKEN
	Value string
}

// findingNames are the variable names suggested for each kind.
var findingNames = map[string]string{
	"an Anthropic API key":          "ANTHROPIC_API_KEY",
	"an OpenAI API key":             "OPENAI_API_KEY",
	"an OpenRouter API key":         "OPENROUTER_API_KEY",
	"a Google API key":              "GOOGLE_API_KEY",
	"an AWS access key id":          "AWS_ACCESS_KEY_ID",
	"an AWS secret access key":      "AWS_SECRET_ACCESS_KEY",
	"a GitHub token":                "GITHUB_TOKEN",
	"a GitLab token":                "GITLAB_TOKEN",
	"a Slack token":                 "SLACK_TOKEN",
	"a Slack app token":             "SLACK_APP_TOKEN",
	"a Groq API key":                "GROQ_API_KEY",
	"a Hugging Face token":          "HF_TOKEN",
	"an npm token":                  "NPM_TOKEN",
	"a PyPI token":                  "PYPI_TOKEN",
	"a Vault token":                 "VAULT_TOKEN",
	"a SendGrid API key":            "SENDGRID_API_KEY",
	"a Google OAuth client secret":  "GOOGLE_CLIENT_SECRET",
	"a Google OAuth access token":   "GOOGLE_ACCESS_TOKEN",
	"a Stripe secret key":           "STRIPE_SECRET_KEY",
	"a private key block":           "PRIVATE_KEY",
	"a JSON web token":              "JWT",
	"an API key":                    "API_KEY",
	"a bearer token":                "BEARER_TOKEN",
	"an API key header":             "API_KEY",
	"a password in a URL":           "URL_PASSWORD",
	"a secret you provided earlier": "SECRET",
}

var (
	// keyBody is what a real private key block has and a mention of one
	// ("why does it start with -----BEGIN…") does not.
	keyBody = regexp.MustCompile(`[A-Za-z0-9+/]{40,}`)
	// longRun tells an sk- key from a hyphenated name that happens to
	// start the same way.
	longRun = regexp.MustCompile(`[A-Za-z0-9]{16,}`)
	// awsSecret is the one secret with no prefix of its own that is named
	// by its variable and has an exact length.
	awsSecret = regexp.MustCompile(`(?i)\baws_secret_access_key\b` + quoted + `\s*[:=]\s*` + quoted + `([A-Za-z0-9+/]{40})(?:[^A-Za-z0-9+/=]|$)`)
)

// Confident returns the credentials in text that are worth interrupting the
// user for, each value once, in no guaranteed order of position.
func Confident(text string) []Finding {
	var out []Finding
	seen := map[string]bool{}
	add := func(kind, value string) {
		if !seen[value] {
			seen[value] = true
			out = append(out, Finding{Kind: kind, Name: findingNames[kind], Value: value})
		}
	}
	for _, v := range registeredValues() {
		if strings.Contains(text, v) {
			add("a secret you provided earlier", v)
		}
	}
	for _, p := range secretPatterns {
		for _, idx := range p.re.FindAllStringIndex(text, -1) {
			v := text[idx[0]:idx[1]]
			switch {
			case p.name == "a private key block":
				if keyBody.MatchString(v) {
					add(p.name, v)
				}
			case !startsWord(text, idx[0]) || placeholder(v):
			case strings.HasPrefix(v, "sk-") && !opaque(v):
			default:
				add(p.name, v)
			}
		}
	}
	for _, idx := range genericKey.FindAllStringIndex(text, -1) {
		if v := text[idx[0]:idx[1]]; !placeholder(v) && opaque(v) && !covered(out, v) {
			add("an API key", v)
		}
	}
	for _, p := range []struct {
		kind  string
		re    *regexp.Regexp
		group int
		ok    func(m []string) bool
	}{
		{"an AWS secret access key", awsSecret, 1, func(m []string) bool { return !placeholder(m[1]) && looksRandom(m[1]) }},
		{"a bearer token", authHeader, 1, func(m []string) bool { return headerToken(m[1]) }},
		{"an API key header", apiKeyHeader, 1, func(m []string) bool { return headerToken(m[1]) }},
		{"a password in a URL", urlPassword, 2, func(m []string) bool {
			return urlPasswordOK(m) && !placeholder(m[2]) && !strings.ContainsAny(m[2][:1], "$%{")
		}},
	} {
		for _, idx := range p.re.FindAllStringSubmatchIndex(text, -1) {
			m := groups(text, idx)
			if v := m[p.group]; p.ok(m) && !covered(out, v) {
				add(p.kind, v)
			}
		}
	}
	return out
}

// startsWord reports whether a match at i is not the tail of a longer word
// ("task-…" holds "sk-…"). A JSON-escaped line break before it is a break.
func startsWord(text string, i int) bool {
	if i == 0 {
		return true
	}
	c := text[i-1]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
		return true
	}
	return i >= 2 && text[i-2] == '\\' && (c == 'n' || c == 't' || c == 'r')
}

// opaque reports whether an sk- string reads as a key rather than a name.
func opaque(v string) bool {
	return strings.ContainsAny(v, "0123456789") && longRun.MatchString(v)
}

// headerToken is a header value that is a token and not a word or a
// variable standing for one.
func headerToken(v string) bool {
	return len(v) >= 16 && !placeholder(v) && !strings.HasPrefix(v, "$") &&
		strings.ContainsAny(v, "0123456789") && strings.ContainsFunc(v, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
}

// covered reports whether v overlaps a value already found.
func covered(found []Finding, v string) bool {
	for _, f := range found {
		if strings.Contains(f.Value, v) || strings.Contains(v, f.Value) {
			return true
		}
	}
	return false
}

// registeredValues are the values given to Register, longest first.
func registeredValues() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	vals := make([]string, 0, len(regVals))
	for v := range regVals {
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool {
		return len(vals[i]) > len(vals[j]) || len(vals[i]) == len(vals[j]) && vals[i] < vals[j]
	})
	return vals
}

// Kinds names what was found for a warning, without any of the values:
// "a GitHub token and an AWS access key id".
func Kinds(found []Finding) string {
	var kinds []string
	seen := map[string]bool{}
	for _, f := range found {
		if !seen[f.Kind] {
			seen[f.Kind] = true
			kinds = append(kinds, f.Kind)
		}
	}
	sort.Strings(kinds)
	if len(kinds) < 2 {
		return strings.Join(kinds, "")
	}
	return strings.Join(kinds[:len(kinds)-1], ", ") + " and " + kinds[len(kinds)-1]
}
