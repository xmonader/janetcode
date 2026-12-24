package quota

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/quota/quotatest"
)

func prov(base string) config.Provider {
	return config.Provider{Type: "openai", BaseURL: base, APIKey: "sk-test"}
}

// ask serves replies (by path) for the provider at base and reports.
func ask(t *testing.T, base string, replies map[string]string) Report {
	t.Helper()
	t.Setenv("JANETCODE_OFFLINE", "")
	target, ok := TargetFor("p", prov(base))
	if !ok {
		t.Fatalf("%s is not a target", base)
	}
	c := &Client{Transport: quotatest.Transport(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("Authorization = %q", got)
		}
		if r.Host != target.base.Host {
			t.Errorf("asked %s, configured %s", r.Host, target.base.Host)
		}
		body, ok := replies[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		io.WriteString(w, body)
	})}
	return c.Fetch(context.Background(), target)
}

func windows(r Report) string {
	var sb strings.Builder
	for _, w := range r.Windows {
		sb.WriteString(w.Name + "=" + until(time.Duration(w.Used*float64(time.Minute))) + ";")
	}
	return sb.String()
}

func TestZaiQuota(t *testing.T) {
	r := ask(t, "https://api.z.ai/api/coding/paas/v4", map[string]string{"/api/monitor/usage/quota/limit": `{"code":200,"success":true,"data":{"level":"pro","limits":[
		{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":12,"nextResetTime":1798139175981},
		{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":34,"nextResetTime":1798639126984},
		{"type":"TIME_LIMIT","unit":5,"number":1,"usage":1000,"currentValue":0,"remaining":1000,"percentage":0}]}}`})
	if r.Err != nil || r.Plan != "pro" {
		t.Fatalf("%+v", r)
	}
	if got, want := windows(r), "5-hour=12m;weekly=34m;monthly web tools=1m;"; got != want {
		t.Fatalf("windows %q, want %q", got, want)
	}
	if !r.Windows[0].Resets.Equal(time.UnixMilli(1798139175981)) {
		t.Fatalf("reset %v", r.Windows[0].Resets)
	}
}

func TestZaiRefusalInA200IsAnError(t *testing.T) {
	r := ask(t, "https://open.bigmodel.cn/api/paas/v4", map[string]string{"/api/monitor/usage/quota/limit": `{"code":401,"success":false,"msg":"secret echo"}`})
	if r.Err == nil || strings.Contains(r.Err.Error(), "echo") {
		t.Fatalf("err = %v", r.Err)
	}
}

func TestKimiUsages(t *testing.T) {
	r := ask(t, "https://api.kimi.com/coding/v1", map[string]string{"/coding/v1/usages": `{
		"usage":{"limit":"100","remaining":"75","resetTime":"2026-12-28T11:37:38.225800Z"},
		"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","used":"9","remaining":"91","resetTime":"2026-12-24T18:37:38Z"}}],
		"usages":{"limit_5h":{"used_ratio":0.5,"reset_time":"2026-12-24T18:37:37Z"},
			"limit_month_total":{"used_ratio":0.04,"reset_time":"2027-01-16T00:00:00Z"},
			"limit_month_code":{"used_ratio":0.04,"reset_time":"2027-01-16T00:00:00Z"}}}`})
	// The ratio outranks the listed count; the week is the "usage" row,
	// given as what remains.
	if got, want := windows(r), "5-hour=50m;weekly=25m;monthly=4m;"; r.Err != nil || got != want {
		t.Fatalf("windows %q (%v), want %q", got, r.Err, want)
	}
}

func TestKimiListedLimitsOnly(t *testing.T) {
	r := ask(t, "https://api.kimi.ai/coding/v1", map[string]string{"/coding/v1/usages": `{
		"limits":[{"window":{"duration":5,"timeUnit":"TIME_UNIT_HOUR"},"detail":{"limit":"200","remaining":"50"}}],
		"boosterWallet":{"balance":{"type":"BOOSTER","amount":"2000000000","amountLeft":"1250000000"},"monthlyChargeLimit":{"currency":"USD","priceInCents":"5000"}}}`})
	if got, want := windows(r), "5-hour=1h 15m;"; r.Err != nil || got != want {
		t.Fatalf("windows %q (%v), want %q", got, r.Err, want)
	}
	if len(r.Balances) != 1 || money(r.Balances[0]) != "$12.50" {
		t.Fatalf("balances %+v", r.Balances)
	}
}

func TestDeepSeekBalance(t *testing.T) {
	r := ask(t, "https://api.deepseek.com/v1", map[string]string{"/user/balance": `{"is_available":false,"balance_infos":[{"currency":"USD","total_balance":"-0.01","granted_balance":"0.00","topped_up_balance":"-0.01"}]}`})
	if r.Err != nil || !r.Exhausted {
		t.Fatalf("%+v", r)
	}
	text := Text([]Report{r}, time.Now())
	if !strings.Contains(text, "-$0.01") || !strings.Contains(text, "used up") {
		t.Fatalf("text:\n%s", text)
	}
}

func TestOpenRouter(t *testing.T) {
	key := `{"data":{"limit":10,"limit_remaining":2,"usage_daily":1.5,"usage_weekly":3,"usage_monthly":8}}`
	r := ask(t, "https://openrouter.ai/api/v1", map[string]string{"/api/v1/key": key, "/api/v1/credits": `{"data":{"total_credits":25,"total_usage":18.5}}`})
	if got, want := windows(r), "key limit=1h 20m;"; r.Err != nil || got != want {
		t.Fatalf("windows %q (%v), want %q", got, r.Err, want)
	}
	if len(r.Balances) != 1 || r.Balances[0].Amount != "6.50" || len(r.Notes) != 1 {
		t.Fatalf("%+v", r)
	}
	// Credits refused: the key's own figures still show.
	r = ask(t, "https://openrouter.ai/api/v1", map[string]string{"/api/v1/key": key})
	if r.Err != nil || len(r.Balances) != 0 || len(r.Windows) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestOnlyKnownHostsOverHTTPSAreAsked(t *testing.T) {
	for _, base := range []string{
		"", "http://api.deepseek.com/v1", "https://api.deepseek.com.evil.test/v1", "https://evil.api.z.ai/v4",
		"https://api.deepseek.com:8443/v1", "https://api.deepseek.com@evil.test/v1", "https://proxy.test/api.deepseek.com",
		"https://api.openai.com/v1", "http://localhost:11434/v1",
	} {
		if _, ok := TargetFor("p", prov(base)); ok {
			t.Errorf("%q would be asked", base)
		}
	}
	if _, ok := TargetFor("p", config.Provider{BaseURL: "https://api.deepseek.com/v1"}); ok {
		t.Error("asked with no key")
	}
}

func TestTargetsPutTheActiveFirstAndAskAnAccountOnce(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{
		"a": prov("https://api.deepseek.com/v1"),
		"b": prov("https://api.deepseek.com"),
		"z": prov("https://api.z.ai/api/coding/paas/v4"),
		"o": prov("https://api.openai.com/v1"),
	}}
	var names []string
	for _, tg := range Targets(cfg, "z") {
		names = append(names, tg.Name)
	}
	if got := strings.Join(names, ","); got != "z,a" {
		t.Fatalf("targets %s", got)
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	t.Setenv("JANETCODE_OFFLINE", "")
	var hits atomic.Int32
	target, _ := TargetFor("p", prov("https://api.deepseek.com/v1"))
	c := &Client{Transport: quotatest.Transport(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "https://evil.test/user/balance", http.StatusFound)
	})}
	r := c.Fetch(context.Background(), target)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "HTTP 302") || hits.Load() != 1 {
		t.Fatalf("err %v after %d requests", r.Err, hits.Load())
	}
}

func TestOfflineAsksNothing(t *testing.T) {
	target, _ := TargetFor("p", prov("https://api.deepseek.com/v1"))
	t.Setenv("JANETCODE_OFFLINE", "1")
	c := &Client{Transport: quotatest.Transport(t, func(http.ResponseWriter, *http.Request) {
		t.Error("a request was made offline")
	})}
	if r := c.Fetch(context.Background(), target); r.Err == nil {
		t.Fatal("no reason given")
	}
}

func TestTextSaysUsedLeftAndReset(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	text := Text([]Report{{Provider: "kimi", Windows: []Window{{Name: "5-hour", Used: 1.42, Resets: now.Add(4*time.Hour + 12*time.Minute)}}}}, now)
	for _, want := range []string{"1% used", "99% left", "resets in 4h 12m (Dec 24 16:12)"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

func TestChip(t *testing.T) {
	r := Report{Windows: []Window{{Short: "5h", Used: 3}, {Short: "wk", Used: 81}}}
	if s, high := r.Chip(); s != "wk 81% used" || !high {
		t.Fatalf("%q %v", s, high)
	}
	r = Report{Balances: []Balance{{Currency: "CNY", Amount: "4.20"}}}
	if s, high := r.Chip(); s != "¥4.20 left" || high {
		t.Fatalf("%q %v", s, high)
	}
}

func TestWarnsOncePerWindowAtEachLevel(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	var w Warner
	n := func(used float64, at, reset time.Time) int {
		return len(w.Warnings(Report{Provider: "p", Windows: []Window{{Name: "5-hour", Used: used, Resets: reset}}}, at))
	}
	reset := now.Add(time.Hour)
	for i, step := range []struct {
		used      float64
		at, reset time.Time
		want      int
	}{
		{79, now, reset, 0},
		{80, now, reset, 1},
		{85, now, reset.Add(time.Minute), 0}, // a sliding reset time is the same window
		{96, now, reset, 1},
		{99, now, reset, 0},
		{82, reset.Add(time.Second), reset.Add(5 * time.Hour), 1}, // the next window
		{10, reset.Add(time.Minute), reset.Add(5 * time.Hour), 0},
		{81, reset.Add(time.Minute), reset.Add(5 * time.Hour), 1}, // emptied early and filled again
	} {
		if got := n(step.used, step.at, step.reset); got != step.want {
			t.Errorf("step %d: %d warnings, want %d", i, got, step.want)
		}
	}
}

func TestAProvidersWordsCannotDriveTheTerminal(t *testing.T) {
	r := ask(t, "https://api.deepseek.com", map[string]string{"/user/balance": `{"balance_infos":[{"currency":"X\u001b[2J","total_balance":"1\u0007"}]}`})
	if text := Text([]Report{r}, time.Now()); strings.ContainsAny(text, "\x1b\x07") {
		t.Fatalf("%q", text)
	}
}
