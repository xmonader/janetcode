package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/session"
)

// shortTTL is a provider that states its lifetime and keys its cache on the
// effort, as Anthropic does.
type shortTTL struct{ fake }

func (*shortTTL) CacheLifetime() time.Duration { return 5 * time.Minute }
func (*shortTTL) SupportsEffort() bool         { return true }

func noticeAgent(t *testing.T, prompt, read int) (*Agent, time.Time) {
	t.Helper()
	p := &shortTTL{}
	a, _ := newAgent(t, &p.fake, nil)
	a.Provider = p
	a.Messages = []llm.Message{llm.TextMessage(llm.RoleUser, strings.Repeat("word ", prompt))}
	at := time.Now()
	a.noteCacheUse(p, "m", "", llm.Usage{InputTokens: prompt - read, CacheReadTokens: read}, at)
	a.Price = &llm.Price{Input: 3}
	return a, at
}

func TestCacheNoticeAfterExpiry(t *testing.T) {
	a, at := noticeAgent(t, 80_000, 70_000)
	if got := a.CacheNotice(at.Add(time.Minute)); got != "" {
		t.Fatalf("warm cache: %q", got)
	}
	got := a.CacheNotice(at.Add(10 * time.Minute))
	for _, want := range []string{"cache expired", "uncached", "~$", "/compact-fast", "/clear"} {
		if !strings.Contains(got, want) {
			t.Fatalf("notice %q lacks %q", got, want)
		}
	}
	if again := a.CacheNotice(at.Add(20 * time.Minute)); again != "" {
		t.Fatalf("said twice for one gap: %q", again)
	}
	// The next call starts a new gap.
	a.noteCacheUse(a.Provider, "m", "", llm.Usage{CacheReadTokens: 80_000}, at.Add(21*time.Minute))
	if a.CacheNotice(at.Add(40*time.Minute)) == "" {
		t.Fatal("no notice for the next gap")
	}
}

func TestCacheNoticeStaysQuiet(t *testing.T) {
	for name, tc := range map[string]struct{ prompt, read int }{
		"small context":  {5_000, 4_000},
		"no cache reads": {80_000, 0},
	} {
		a, at := noticeAgent(t, tc.prompt, tc.read)
		if got := a.CacheNotice(at.Add(time.Hour)); got != "" {
			t.Errorf("%s: %q", name, got)
		}
		a.Model = "other"
		if got := a.CacheNotice(at.Add(time.Second)); got != "" {
			t.Errorf("%s, switched: %q", name, got)
		}
	}
	// A history cleared since has nothing to lose.
	a, at := noticeAgent(t, 80_000, 70_000)
	a.Messages = nil
	if got := a.CacheNotice(at.Add(time.Hour)); got != "" {
		t.Errorf("cleared: %q", got)
	}
}

func TestCacheNoticeOnSwitch(t *testing.T) {
	a, at := noticeAgent(t, 80_000, 70_000)
	a.Model = "other"
	if got := a.CacheNotice(at.Add(time.Second)); !strings.Contains(got, "new model has nothing cached") {
		t.Fatalf("model switch: %q", got)
	}
	if got := a.CacheNotice(at.Add(time.Hour)); got != "" {
		t.Fatalf("the same loss said again on expiry: %q", got)
	}
	a, at = noticeAgent(t, 80_000, 70_000)
	a.Effort = "high"
	if got := a.CacheNotice(at.Add(time.Second)); !strings.Contains(got, "effort") {
		t.Fatalf("effort change: %q", got)
	}
}

func TestCacheClockRestored(t *testing.T) {
	a, _ := noticeAgent(t, 80_000, 70_000)
	then := time.Now().Add(-3 * time.Hour)
	a.restoreCacheClock([]session.Event{{Type: session.TypeAssistant, Time: then, Model: "m", Provider: "fake",
		Usage: &llm.Usage{InputTokens: 10_000, CacheReadTokens: 70_000}}})
	if got := a.CacheNotice(time.Now()); !strings.Contains(got, "idle 3h") {
		t.Fatalf("resumed: %q", got)
	}
}
