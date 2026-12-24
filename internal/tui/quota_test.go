package tui

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/quota"
	"github.com/xmonader/janetcode/internal/quota/quotatest"
)

// quotaHarness is a session on a Kimi provider whose usage endpoint is
// faked: used is the 5-hour ratio it answers, asked counts the requests.
func quotaHarness(t *testing.T, provider string, used *string, asked *atomic.Int32) *harness {
	t.Helper()
	t.Setenv("JANETCODE_OFFLINE", "")
	opts := fakeOptions(t)
	opts.Provider = provider
	opts.Config = &config.Config{Provider: provider, Providers: map[string]config.Provider{
		"kimi": {Type: "openai", BaseURL: "https://api.kimi.com/coding/v1", APIKey: "k"},
		"fake": {Type: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "k"},
	}}
	opts.Quota = &quota.Client{Transport: quotatest.Transport(t, func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		if *used == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, `{"usages":{"limit_5h":{"used_ratio":`+*used+`}}}`)
	})}
	return newHarnessFor(t, opts)
}

// pollQuotaNow looks the quota up the way a tick would; false when the
// tick would not have asked.
func (h *harness) pollQuotaNow() bool {
	cmd := h.m.pollQuota()
	if cmd == nil {
		return false
	}
	h.update(cmd())
	return true
}

func TestTheStatusLineShowsThePlanAndWarnsOnce(t *testing.T) {
	used, asked := "0.12", &atomic.Int32{}
	h := quotaHarness(t, "kimi", &used, asked)
	if !h.pollQuotaNow() || !strings.Contains(ansi.Strip(h.m.statusView()), "5h 12% used") {
		t.Fatalf("status: %q", ansi.Strip(h.m.statusView()))
	}
	if h.pollQuotaNow() {
		t.Fatal("asked again at once")
	}
	// Five minutes on, an idle session still does not ask.
	h.m.quota.at = time.Now().Add(-quotaEvery)
	if h.pollQuotaNow() {
		t.Fatal("asked again with nothing spent")
	}
	used = "0.83"
	for range 2 {
		h.m.quota.at, h.m.quota.spent = time.Now().Add(-quotaEvery), -1
		if !h.pollQuotaNow() {
			t.Fatal("did not ask once due")
		}
	}
	if got := strings.Count(ansi.Strip(h.m.View()), "warning: kimi: 83% of the 5-hour limit is used"); got != 1 {
		t.Fatalf("%d warnings:\n%s", got, ansi.Strip(h.m.View()))
	}
	// Running out outlives a short window, where other counts yield.
	tall := h.m.height
	h.m.height = 12
	if got := ansi.Strip(h.m.statusView()); strings.Count(got, "5h 83% used") != 1 {
		t.Fatalf("short window: %q", got)
	}
	h.m.height = tall
	// A failure drops the figure and says nothing.
	used = ""
	h.m.quota.at, h.m.quota.spent = time.Now().Add(-quotaEvery), -1
	h.pollQuotaNow()
	if view := ansi.Strip(h.m.View()); strings.Contains(ansi.Strip(h.m.statusView()), "% used") || strings.Contains(view, "HTTP 500") {
		t.Fatalf("view:\n%s", view)
	}
}

func TestUsageShowsThePlanOfEveryProviderItCanAsk(t *testing.T) {
	used, asked := "0.4", &atomic.Int32{}
	h := quotaHarness(t, "fake", &used, asked)
	if h.pollQuotaNow() || asked.Load() != 0 {
		t.Fatal("polled for a provider with no known endpoint")
	}
	cmd, ran := h.m.cmdUsage("/usage", []string{"/usage"})
	if !ran {
		t.Fatal("/usage asked nothing")
	}
	h.update(cmd())
	view := ansi.Strip(h.m.View())
	for _, want := range []string{"session tokens", "plan and balance", "kimi", "40% used,  60% left"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	if asked.Load() != 1 {
		t.Fatalf("%d requests", asked.Load())
	}
}

func TestQuotaStatusOffLeavesItToUsage(t *testing.T) {
	used, asked := "0.4", &atomic.Int32{}
	h := quotaHarness(t, "kimi", &used, asked)
	off := false
	h.m.opts.Config.QuotaStatus = &off
	if h.pollQuotaNow() || asked.Load() != 0 {
		t.Fatal("polled with quota_status off")
	}
}
