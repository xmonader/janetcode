package llm

import (
	"net/http"
	"testing"
	"time"
)

func TestReadUsageLimit(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	in4h := now.Add(4 * time.Hour)
	hdr := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return h
	}
	for name, c := range map[string]struct {
		status int
		h      http.Header
		body   string
		want   bool
		window string
		resets time.Time
	}{
		"seconds in the body":      {429, nil, `{"error":{"message":"5-hour usage limit reached","resets_in":14400}}`, true, "5-hour", in4h},
		"words":                    {429, nil, "Weekly usage limit reached. Resets in 2 days 3 hours.", true, "weekly", now.Add(51 * time.Hour)},
		"go duration":              {429, nil, "usage limit reached (resets in 4h0m0s)", true, "", in4h},
		"Retry-After":              {429, hdr("Retry-After", "14400"), "Rate limit exceeded", true, "", in4h},
		"Retry-After date":         {429, hdr("Retry-After", in4h.Format(http.TimeFormat)), "You reached your usage limit", true, "", in4h},
		"timestamp with zone":      {429, nil, "Usage limit reached. Your limit will reset at 2026-03-10T16:00:00Z", true, "", in4h},
		"epoch field":              {403, nil, `{"message":"monthly quota exhausted","reset_at":1773158400}`, true, "monthly", time.Unix(1773158400, 0)},
		"anthropic unified":        {429, hdr("anthropic-ratelimit-unified-status", "rejected", "anthropic-ratelimit-unified-representative-claim", "seven_day", "anthropic-ratelimit-unified-reset", "1773158400"), "would exceed your account's rate limit", true, "weekly", time.Unix(1773158400, 0)},
		"no time":                  {429, nil, "Usage limit reached for 5 hour. Your limit will reset at 2026-03-10 16:00:00", true, "5-hour", time.Time{}},
		"per minute":               {429, hdr("Retry-After", "600"), "Rate limit reached: requests per minute", false, "", time.Time{}},
		"short throttle":           {429, hdr("Retry-After", "20"), "Rate limit exceeded", false, "", time.Time{}},
		"rate limit without time":  {429, nil, "Rate limit exceeded", false, "", time.Time{}},
		"empty balance":            {429, hdr("Retry-After", "3600"), "You exceeded your current quota, check your plan and billing details", false, "", time.Time{}},
		"credit balance":           {429, nil, "Your credit balance is too low; usage limit reached, resets in 5 hours", false, "", time.Time{}},
		"invalid key":              {403, hdr("Retry-After", "3600"), "invalid api key: usage limit", false, "", time.Time{}},
		"unauthorised":             {401, hdr("Retry-After", "3600"), "usage limit reached", false, "", time.Time{}},
		"payment required":         {402, nil, "usage limit reached, resets in 5 hours", false, "", time.Time{}},
		"a time already past":      {429, nil, `{"message":"usage limit reached","reset_at":"2026-03-10T11:00:00Z"}`, true, "", time.Time{}},
		"a time nobody would name": {429, nil, `{"message":"usage limit reached","resets_in":99999999999}`, true, "", time.Time{}},
	} {
		got := ReadUsageLimit(c.status, c.h, c.body, now)
		if (got != nil) != c.want {
			t.Errorf("%s: limit = %+v, want one: %v", name, got, c.want)
			continue
		}
		if got != nil && (got.Window != c.window || !got.Resets.Equal(c.resets)) {
			t.Errorf("%s: %q resets %v, want %q %v", name, got.Window, got.Resets, c.window, c.resets)
		}
	}
}

type limitErr struct{ l *UsageLimit }

func (e limitErr) Error() string           { return "weekly quota exceeded (HTTP 403)" }
func (e limitErr) UsageLimit() *UsageLimit { return e.l }

// A window that resets by itself is not an empty account or a bad key.
func TestExplainUsageLimitSaysToWait(t *testing.T) {
	how := Remedies{Model: "with /model"}
	f := Explain(limitErr{&UsageLimit{Window: "weekly", Resets: time.Now().Add(time.Hour)}}, "zai", how)
	if f.Headline != "Weekly usage limit reached" || f.Next != "Wait for it to reset, or switch model with /model." || f.Retry {
		t.Fatalf("got %+v", f)
	}
	// With no reset known the old advice stands.
	if f := Explain(limitErr{&UsageLimit{Window: "weekly"}}, "zai", how); f.Headline != "Authentication failed" {
		t.Fatalf("got %+v", f)
	}
}
