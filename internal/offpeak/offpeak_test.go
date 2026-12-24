package offpeak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// live is DeepSeek's old window with no end date, as a table for tests
// that need a window in force.
var live = Table{{Provider: "deepseek", Models: []string{"deepseek-chat"}, Start: "16:30", End: "00:30", Multiplier: 0.5}}

func TestMultiplierAcrossMidnight(t *testing.T) {
	for _, c := range []struct {
		when string
		want float64
	}{
		{"2026-10-10T16:29:00Z", 1},
		{"2026-10-10T16:30:00Z", 0.5},
		{"2026-10-10T23:59:00Z", 0.5},
		{"2026-10-11T00:29:00Z", 0.5},
		{"2026-10-11T00:30:00Z", 1},
		{"2026-10-11T03:56:00+02:00", 1}, // 01:56 UTC: r13's start
	} {
		if got := live.Multiplier("", "deepseek/deepseek-chat", at(c.when)); got != c.want {
			t.Errorf("%s: %v, want %v", c.when, got, c.want)
		}
	}
	if got := live.Multiplier("", "xiaomi/mimo-v2.6-flash", at("2026-10-10T20:00:00Z")); got != 1 {
		t.Fatalf("a model no window names is full price: %v", got)
	}
}

const ds = "https://api.deepseek.com/v1"

// DeepSeek's peak hours are 01:00-04:00 and 06:00-10:00 UTC, Monday to
// Friday, the start included and the end not.
func TestDefaultPeakHours(t *testing.T) {
	d := Default()
	for _, c := range []struct {
		when string
		peak bool
	}{
		{"2026-12-24T00:59:59Z", false},
		{"2026-12-24T01:00:00Z", true},
		{"2026-12-24T03:59:59Z", true},
		{"2026-12-24T04:00:00Z", false},
		{"2026-12-24T05:59:00Z", false},
		{"2026-12-24T06:00:00Z", true},
		{"2026-12-24T09:59:00Z", true},
		{"2026-12-24T10:00:00Z", false},
		{"2026-12-24T23:00:00Z", false},
		{"2026-12-25T09:00:00Z", true},  // Friday
		{"2026-12-26T02:00:00Z", false}, // Saturday
		{"2026-12-27T07:00:00Z", false}, // Sunday
		{"2026-12-28T01:00:00Z", true},  // Monday
		// The same instant written in the user's zone: 17:30 Thursday in
		// Los Angeles is 01:30 Friday UTC, and 18:30 Friday there is
		// Saturday UTC.
		{"2026-12-24T17:30:00-08:00", true},
		{"2026-12-25T18:30:00-08:00", false},
		// National Day, a Thursday.
		{"2026-10-01T02:00:00Z", false},
		// A year whose holidays are not listed is billed as peak.
		{"2027-10-01T02:00:00Z", true},
	} {
		want := DeepSeekMultiplier
		if c.peak {
			want = 1
		}
		for _, model := range []string{"deepseek-flash", "deepseek-v4-pro", "deepseek-v4-flash"} {
			if got := d.Multiplier(ds, model, at(c.when)); got != want {
				t.Errorf("%s %s: %v, want %v", c.when, model, got, want)
			}
		}
	}
}

// The discount is DeepSeek's: the same model bought elsewhere has none.
func TestDefaultIsDeepSeeksOwnHostOnly(t *testing.T) {
	night := at("2026-12-24T12:00:00Z")
	d := Default()
	for endpoint, want := range map[string]float64{
		"https://api.deepseek.com/anthropic": 0.5,
		"https://API.DeepSeek.com./v1":       0.5,
		"https://openrouter.ai/api/v1":       1,
		"https://api.deepseek.com.evil/v1":   1,
		"http://localhost:8080/v1":           1,
		"":                                   1,
	} {
		if got := d.Multiplier(endpoint, "deepseek-v4-pro", night); got != want {
			t.Errorf("%q: %v, want %v", endpoint, got, want)
		}
	}
	if d.Multiplier(ds, "deepseek-chat", night) != 1 {
		t.Error("a model the price page does not list is billed as peak")
	}
}

func TestPeakUntil(t *testing.T) {
	end, ok := Default().PeakUntil(ds, "deepseek-flash", at("2026-12-24T07:15:00Z"))
	if !ok || !end.Equal(at("2026-12-24T10:00:00Z")) {
		t.Fatalf("%v %v", end, ok)
	}
	for _, when := range []string{"2026-12-24T04:00:00Z", "2026-12-26T07:00:00Z"} {
		if _, ok := Default().PeakUntil(ds, "deepseek-flash", at(when)); ok {
			t.Errorf("%s is not peak", when)
		}
	}
}

// Two peaks a day: a job waits for the gap it fits in, or for the night.
func TestScheduleAroundTheBuiltInPeaks(t *testing.T) {
	for _, c := range []struct {
		now, deadline string
		est           time.Duration
		start         string
	}{
		{"2026-12-24T02:00:00Z", "2026-12-25T00:00:00Z", time.Hour, "2026-12-24T04:00:00Z"},
		{"2026-12-24T02:00:00Z", "2026-12-25T00:00:00Z", 3 * time.Hour, "2026-12-24T10:00:00Z"},
		{"2026-12-24T12:00:00Z", "2026-12-25T12:00:00Z", 3 * time.Hour, "2026-12-24T12:00:00Z"},
		// Friday's last peak, then the weekend.
		{"2026-12-25T06:00:00Z", "2026-12-28T00:00:00Z", 24 * time.Hour, "2026-12-25T10:00:00Z"},
	} {
		p := Default().Schedule(ds, "deepseek-v4-pro", at(c.now), at(c.deadline), c.est)
		if !p.Start.Equal(at(c.start)) || p.Multiplier != 0.5 {
			t.Errorf("%+v: %+v", c, p)
		}
	}
}

func TestScheduleWaitsForTheWindowWhenTheDeadlineAllows(t *testing.T) {
	now := at("2026-10-10T10:00:00Z")
	p := live.Schedule("", "deepseek-chat", now, at("2026-10-11T08:00:00Z"), 4*time.Hour)
	if !p.Start.Equal(at("2026-10-10T16:30:00Z")) || p.Multiplier != 0.5 || p.Now != 1 {
		t.Fatalf("plan %+v", p)
	}
	if p.Wait(now) != 6*time.Hour+30*time.Minute {
		t.Fatalf("wait %s", p.Wait(now))
	}
}

// TestScheduleDeadlineWins: a run that cannot fit the window before the
// deadline starts where it costs least while still finishing in time —
// partly in the window, or now.
func TestScheduleDeadlineWins(t *testing.T) {
	now := at("2026-10-10T10:00:00Z")
	// Must finish by 18:00: the best is to start at 14:00 and catch 1.5h
	// of the window — not to wait for 16:30 and miss the deadline.
	p := live.Schedule("", "deepseek-chat", now, at("2026-10-10T18:00:00Z"), 4*time.Hour)
	if !p.Start.Equal(at("2026-10-10T14:00:00Z")) || p.Multiplier >= 1 {
		t.Fatalf("plan %+v", p)
	}
	// A run a little over four hours must start a minute earlier: rounding
	// its length down to whole minutes planned a finish past the deadline.
	p = live.Schedule("", "deepseek-chat", now, at("2026-10-10T18:00:00Z"), 4*time.Hour+30*time.Second)
	if end := p.Start.Add(4*time.Hour + 30*time.Second); end.After(at("2026-10-10T18:00:00Z")) {
		t.Fatalf("plan %+v finishes at %s, past the deadline", p, end)
	}
	// A deadline that leaves no room is "start now".
	for _, dl := range []string{"2026-10-10T09:00:00Z", "2026-10-10T12:00:00Z"} {
		if p := live.Schedule("", "deepseek-chat", now, at(dl), 4*time.Hour); !p.Start.Equal(now) {
			t.Fatalf("deadline %s: %+v", dl, p)
		}
	}
	// Already inside the window: no reason to wait.
	in := at("2026-10-10T17:00:00Z")
	if p := live.Schedule("", "deepseek-chat", in, at("2026-10-11T17:00:00Z"), time.Hour); !p.Start.Equal(in) || p.Multiplier != 0.5 {
		t.Fatalf("in window: %+v", p)
	}
	// No window for the model: start now at full price.
	if p := live.Schedule("", "mimo", now, at("2026-10-11T08:00:00Z"), time.Hour); !p.Start.Equal(now) || p.Multiplier != 1 {
		t.Fatalf("uncovered: %+v", p)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if tb, err := Load(filepath.Join(dir, "missing.json")); err != nil || len(tb) != len(Default()) {
		t.Fatalf("missing file is the default: %v %d", err, len(tb))
	}
	path := filepath.Join(dir, "offpeak.json")
	os.WriteFile(path, []byte(`[{"provider":"x","models":["m"],"start":"22:00","end":"06:00","multiplier":0.4}]`), 0o644)
	tb, err := Load(path)
	if err != nil || len(tb) != 1 || tb.Multiplier("", "m", at("2026-10-10T23:00:00Z")) != 0.4 {
		t.Fatalf("%v %+v", err, tb)
	}
	for body, want := range map[string]string{
		`[{"models":["m"],"start":"25:00","end":"06:00","multiplier":0.4}]`:                        "HH:MM",
		`[{"models":["m"],"start":"22:00","end":"06:00","multiplier":1.5}]`:                        "fraction",
		`[{"models":[],"start":"22:00","end":"06:00","multiplier":0.5}]`:                           "no models",
		`[{"models":["m"],"start":"22:00","end":"06:00","multiplier":0.5,"until":"next tuesday"}]`: "cannot parse",
		`[{"models":["m"],"peaks":["04:00-01:00"],"multiplier":0.5}]`:                              "does not end after",
		`[{"models":["m"],"start":"22:00","peaks":["01:00-04:00"],"multiplier":0.5}]`:              "not both",
		`[{"models":["m"],"peaks":["01:00-04:00"],"holidays":["May 1"],"multiplier":0.5}]`:         "cannot parse",
	} {
		os.WriteFile(path, []byte(body), 0o644)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", body, err)
		}
	}
}
