package llm

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A subscription window that is used up (five hours, a week) is not a
// failure a backoff clears, but it does end by itself, and a provider
// that says when lets a front end carry the turn on then. This reads that
// from a refusal. It never guesses: a time is taken only from a header or
// a field that names one, or from "resets in 3 hours" in so many words.

// UsageLimit is a plan's usage window that is used up.
type UsageLimit struct {
	// Window is "5-hour", "weekly" and the like, "" when not named.
	Window string
	// Resets is when the window empties; zero when the provider does not say.
	Resets time.Time
}

// Name is the limit in words.
func (l UsageLimit) Name() string {
	if l.Window == "" {
		return "usage limit"
	}
	return l.Window + " usage limit"
}

// UsageLimitError is a provider error that was read as a used-up window.
type UsageLimitError interface {
	error
	// UsageLimit is what the refusal said, nil when it was something else.
	UsageLimit() *UsageLimit
}

// UsageLimitOf is the used-up window err reports, if it reports one.
func UsageLimitOf(err error) (UsageLimit, bool) {
	var ue UsageLimitError
	if errors.As(err, &ue) {
		if l := ue.UsageLimit(); l != nil {
			return *l, true
		}
	}
	return UsageLimit{}, false
}

// LimitWindowHeader names the window for a transport that rewrites a
// refusal's body (opencode), so the word is not lost with it.
const LimitWindowHeader = "X-Janetcode-Limit-Window"

var (
	// An empty balance is not a window: it does not fill up again.
	limitBalance = regexp.MustCompile(`(?i)insufficient[ _](account )?(funds|balance|credits?)|credit balance|available balance|current quota|billing details|out of credits?|no (remaining )?(funds|balance|credits?)|invalid[ _](x-)?api[ _-]?key`)
	// A per-minute throttle is the retry policy's to wait out.
	limitBurst = regexp.MustCompile(`(?i)per[- _](minute|min|second|sec)\b|\b(rpm|tpm)\b|requests? per|too many requests`)
	// A plan or window limit, named as one.
	limitPlan = regexp.MustCompile(`(?i)(usage|subscription|monthly|weekly|daily|5[- ]?hour|five[- ]hour|plan|quota)[^.]{0,80}(limit|reached|exceed|exhaust)`)
	// A limit of some kind: only a reset far off makes it a window.
	limitAny = regexp.MustCompile(`(?i)limit[^.]{0,60}(reached|exceeded|exhausted)|(reached|exceeded|hit)[^.]{0,60}limit`)

	limitWindows = []struct {
		re   *regexp.Regexp
		name string
	}{
		{regexp.MustCompile(`(?i)\b(5|five)[- _]?hour`), "5-hour"},
		{regexp.MustCompile(`(?i)weekly|\b7[- _]?day|seven[_ -]day`), "weekly"},
		{regexp.MustCompile(`(?i)monthly`), "monthly"},
		{regexp.MustCompile(`(?i)daily`), "daily"},
	}

	limitResetIn = regexp.MustCompile(`(?i)(?:reset|retry|try again|available|renew)[^.\d\n]{0,40}?\bin\s+((?:\d+\s*[a-z]+[\s,]*(?:and\s+)?)+)`)
	limitPart    = regexp.MustCompile(`(?i)(\d+)\s*([a-z]+)`)
	// A written time counts only with its zone: without one it could be
	// hours out.
	limitResetAt = regexp.MustCompile(`(?i)reset[^.\n]{0,40}?\bat\s+(\d{4}-\d\d-\d\dT\d\d:\d\d(?::\d\d(?:\.\d+)?)?(?:Z|[+-]\d\d:?\d\d))`)
)

const (
	// minWindowReset tells a window from a throttle that lifts by itself
	// within the retry policy's own patience.
	minWindowReset = 2 * time.Minute
	maxWindowReset = 365 * 24 * time.Hour
)

// LimitWindowName is the window a refusal's words name, "" for none.
func LimitWindowName(text string) string {
	for _, w := range limitWindows {
		if w.re.MatchString(text) {
			return w.name
		}
	}
	return ""
}

// ReadUsageLimit reads a refusal: its status, headers (nil for an error
// frame inside a stream) and raw body. It is nil for anything but a
// used-up window: a throttle, an empty balance, a rejected key. It is
// called where the response is still whole, and keeps none of its text.
func ReadUsageLimit(status int, h http.Header, body string, now time.Time) *UsageLimit {
	if status != http.StatusTooManyRequests && status != http.StatusForbidden {
		return nil
	}
	if limitBalance.MatchString(body) {
		return nil
	}
	if h == nil {
		h = http.Header{}
	}
	retry := retryAfterTime(h.Get("Retry-After"), now)
	// Anthropic's subscription windows say so in headers, whatever the
	// message is.
	if strings.EqualFold(h.Get("anthropic-ratelimit-unified-status"), "rejected") {
		claim := h.Get("anthropic-ratelimit-unified-representative-claim")
		l := &UsageLimit{Window: LimitWindowName(claim), Resets: epochTime(h.Get("anthropic-ratelimit-unified-reset"))}
		if !l.Resets.After(now) {
			l.Resets = retry
		}
		return boundedLimit(l, now)
	}
	if limitBurst.MatchString(body) {
		return nil
	}
	// Where two places name a time, the later: waking early only fails.
	reset := retry
	if t := bodyReset(body, now); t.After(reset) {
		reset = t
	}
	if !limitPlan.MatchString(body) && (reset.IsZero() || !limitAny.MatchString(body)) {
		return nil
	}
	window := h.Get(LimitWindowHeader)
	if window == "" {
		window = body
	}
	return boundedLimit(&UsageLimit{Window: LimitWindowName(window), Resets: reset}, now)
}

// boundedLimit drops a reset that is not believable, and a limit that
// lifts so soon that it is an ordinary throttle.
func boundedLimit(l *UsageLimit, now time.Time) *UsageLimit {
	switch d := l.Resets.Sub(now); {
	case l.Resets.IsZero():
	case d <= 0 || d > maxWindowReset:
		l.Resets = time.Time{}
	case d < minWindowReset:
		return nil
	}
	return l
}

func retryAfterTime(v string, now time.Time) time.Time {
	v = strings.TrimSpace(v)
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		return after(float64(secs), now)
	}
	if at, err := http.ParseTime(v); err == nil && at.After(now) {
		return at
	}
	return time.Time{}
}

func after(seconds float64, now time.Time) time.Time {
	if seconds <= 0 || seconds > maxWindowReset.Seconds() {
		return time.Time{}
	}
	return now.Add(time.Duration(seconds * float64(time.Second)))
}

// epochTime reads a unix time in seconds or milliseconds, or an RFC 3339
// stamp.
func epochTime(v any) time.Time {
	var n float64
	switch t := v.(type) {
	case float64:
		n = t
	case string:
		s := strings.TrimSpace(t)
		if at, err := time.Parse(time.RFC3339, s); err == nil {
			return at
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}
		}
		n = f
	}
	if n > 1e12 {
		n /= 1000
	}
	if n < 1e9 || n > 1e11 {
		return time.Time{}
	}
	return time.Unix(int64(n), 0)
}

// bodyReset is the latest reset a body names, zero when it names none.
func bodyReset(body string, now time.Time) time.Time {
	var best time.Time
	take := func(t time.Time) {
		if t.After(now) && t.After(best) {
			best = t
		}
	}
	var root any
	if json.Unmarshal([]byte(body), &root) == nil {
		jsonResets(root, now, take)
	}
	for _, m := range limitResetIn.FindAllStringSubmatch(body, -1) {
		var secs float64
		for _, p := range limitPart.FindAllStringSubmatch(m[1], -1) {
			n, err := strconv.ParseFloat(p[1], 64)
			unit := strings.ToLower(p[2])
			i := slices.IndexFunc(durationUnits, func(u durationUnit) bool { return slices.Contains(u.names, unit) })
			if err != nil || i < 0 {
				break
			}
			secs += n * durationUnits[i].seconds
		}
		take(after(secs, now))
	}
	for _, m := range limitResetAt.FindAllStringSubmatch(body, -1) {
		take(epochTime(strings.ToUpper(m[1])))
	}
	return best
}

type durationUnit struct {
	names   []string
	seconds float64
}

var durationUnits = []durationUnit{
	{[]string{"d", "day", "days"}, 24 * 3600},
	{[]string{"h", "hr", "hrs", "hour", "hours"}, 3600},
	{[]string{"m", "min", "mins", "minute", "minutes"}, 60},
	{[]string{"s", "sec", "secs", "second", "seconds"}, 1},
}

func jsonResets(v any, now time.Time, take func(time.Time)) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			switch strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(k)) {
			case "retryafter", "retryafterseconds", "retryinseconds", "resetin", "resetsin", "resetinseconds", "resetsinseconds", "secondsuntilreset":
				if n, ok := val.(float64); ok {
					take(after(n, now))
				}
			case "resetat", "resetsat", "resettime", "nextresettime", "resettimestamp":
				take(epochTime(val))
			}
			jsonResets(val, now, take)
		}
	case []any:
		for _, val := range t {
			jsonResets(val, now, take)
		}
	}
}
