// Package offpeak knows when a provider charges less, and schedules headless
// work (a benchmark, a batch eval, a scripted -p run) into those hours before
// a deadline. The same window decides what a call made now is billed at, so
// the price shown and the wait are never two different answers.
//
// Which providers discount, when, and by how much is data, not code: a
// Table of Windows, the built-in one (Default) overridden for scheduling by
// a JSON file in the config directory, because providers change these terms.
// A window carries the dates it applies between, so an expired one stays in
// the table as a record and simply never matches.
package offpeak

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Now is the clock a call is priced by. A variable so tests can fix it.
var Now = time.Now

// Window is one discount. Its hours are either Start to End every day, UTC
// ("16:30" to "00:30" crosses midnight), or everything outside Peaks: the
// peak hours of Monday to Friday, UTC, with weekends and Holidays discounted
// all day. The price is multiplied by Multiplier, for the models whose name
// contains one of Models.
type Window struct {
	Provider string `json:"provider"`
	// Host, when set, limits the window to calls sent to this host: the
	// discount is the vendor's own, not a broker's selling the same model.
	Host   string   `json:"host,omitempty"`
	Models []string `json:"models"`
	Start  string   `json:"start,omitempty"`
	End    string   `json:"end,omitempty"`
	// Peaks are "HH:MM-HH:MM" ranges, start included and end not.
	Peaks []string `json:"peaks,omitempty"`
	// Holidays are dates (YYYY-MM-DD, in China Standard Time) that count
	// like a weekend. Only used with Peaks.
	Holidays []string `json:"holidays,omitempty"`
	// Multiplier is the fraction of the peak price paid inside the window:
	// 0.5 is half price.
	Multiplier float64 `json:"multiplier"`
	// From and Until bound the dates the window applies, RFC 3339; empty is
	// unbounded. A provider that ends a discount gets an Until, not a
	// deleted row.
	From  string `json:"from,omitempty"`
	Until string `json:"until,omitempty"`
	Note  string `json:"note,omitempty"`
}

// Table is every window known.
type Table []Window

// DeepSeekMultiplier is the share of DeepSeek's peak price an off-peak call
// costs.
const DeepSeekMultiplier = 0.5

// chinaTime dates the holidays. China has no daylight saving.
var chinaTime = time.FixedZone("CST", 8*60*60)

// chinaHolidays are the public holidays of 2026 as the State Council
// announced them (taken from DeepSeek-Reasonix's internal/billing). A year
// not listed here has its holidays billed as peak, which overstates a cost
// and never understates it.
var chinaHolidays = []string{
	"2026-01-01", "2026-01-02", "2026-01-03",
	"2026-02-15", "2026-02-16", "2026-02-17", "2026-02-18", "2026-02-19", "2026-02-20", "2026-02-21", "2026-02-22", "2026-02-23",
	"2026-04-04", "2026-04-05", "2026-04-06",
	"2026-05-01", "2026-05-02", "2026-05-03", "2026-05-04", "2026-05-05",
	"2026-06-19", "2026-06-20", "2026-06-21",
	"2026-09-25", "2026-09-26", "2026-09-27",
	"2026-10-01", "2026-10-02", "2026-10-03", "2026-10-04", "2026-10-05", "2026-10-06", "2026-10-07",
}

// Default is the built-in table: DeepSeek's off-peak rate, from
// https://api-docs.deepseek.com/quick_start/pricing (read 2026-12-24).
// deepseek-v4-flash is an old name DeepSeek serves with deepseek-flash.
func Default() Table {
	return Table{{
		Provider: "deepseek", Host: "api.deepseek.com",
		Models:     []string{"deepseek-flash", "deepseek-v4-flash", "deepseek-v4-pro"},
		Peaks:      []string{"01:00-04:00", "06:00-10:00"},
		Holidays:   chinaHolidays,
		Multiplier: DeepSeekMultiplier,
		Note:       "half price outside weekday peak hours and on Chinese public holidays",
	}}
}

// Load reads a table from path, a JSON array of windows. A missing file
// is the built-in table; a present one replaces it whole, so a row can be
// corrected or withdrawn without a release.
func Load(path string) (Table, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, err
	}
	var t Table
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, w := range t {
		if err := w.check(); err != nil {
			return nil, fmt.Errorf("%s: window %d: %w", path, i+1, err)
		}
	}
	return t, nil
}

func (w Window) check() error {
	if len(w.Peaks) > 0 && (w.Start != "" || w.End != "") {
		return errors.New("give start and end, or peaks, not both")
	}
	if len(w.Peaks) == 0 {
		if _, err := clock(w.Start); err != nil {
			return err
		}
		if _, err := clock(w.End); err != nil {
			return err
		}
	}
	for _, p := range w.Peaks {
		if _, _, err := span(p); err != nil {
			return err
		}
	}
	for _, d := range w.Holidays {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return err
		}
	}
	if !(w.Multiplier >= 0 && w.Multiplier <= 1) {
		return fmt.Errorf("multiplier %v is not a fraction of the peak price", w.Multiplier)
	}
	if len(w.Models) == 0 {
		return errors.New("no models")
	}
	for _, s := range []string{w.From, w.Until} {
		if s != "" {
			if _, err := time.Parse(time.RFC3339, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// clock parses "HH:MM" into minutes after midnight.
func clock(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a UTC time of day (HH:MM)", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// span parses a "HH:MM-HH:MM" range within one day.
func span(s string) (from, to int, err error) {
	a, b, _ := strings.Cut(s, "-")
	if from, err = clock(a); err != nil {
		return 0, 0, err
	}
	if to, err = clock(b); err != nil {
		return 0, 0, err
	}
	if to <= from {
		return 0, 0, fmt.Errorf("peak %q does not end after it starts", s)
	}
	return from, to, nil
}

// sells reports whether the window is about model as sold at endpoint, a
// base URL.
func (w Window) sells(endpoint, model string) bool {
	if w.Host != "" {
		u, err := url.Parse(endpoint)
		if err != nil || !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), w.Host) {
			return false
		}
	}
	m := strings.ToLower(model)
	return slices.ContainsFunc(w.Models, func(name string) bool {
		return name != "" && strings.Contains(m, strings.ToLower(name))
	})
}

// matches reports whether the window prices model at instant at.
func (w Window) matches(endpoint, model string, at time.Time) bool {
	if !w.sells(endpoint, model) {
		return false
	}
	if from, err := time.Parse(time.RFC3339, w.From); err == nil && at.Before(from) {
		return false
	}
	if until, err := time.Parse(time.RFC3339, w.Until); err == nil && !at.Before(until) {
		return false
	}
	u := at.UTC()
	now := u.Hour()*60 + u.Minute()
	if len(w.Peaks) > 0 {
		if d := u.Weekday(); d == time.Saturday || d == time.Sunday {
			return true
		}
		if slices.Contains(w.Holidays, at.In(chinaTime).Format(time.DateOnly)) {
			return true
		}
		return !slices.ContainsFunc(w.Peaks, func(p string) bool {
			from, to, err := span(p)
			return err == nil && now >= from && now < to
		})
	}
	start, err1 := clock(w.Start)
	end, err2 := clock(w.End)
	if err1 != nil || err2 != nil {
		return false
	}
	if start <= end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

// PeakUntil is when the peak hours running at at end, for model sold at
// endpoint. ok is false outside peak hours and for a model no window prices
// by peak hours.
func (t Table) PeakUntil(endpoint, model string, at time.Time) (end time.Time, ok bool) {
	for _, w := range t {
		if len(w.Peaks) == 0 || !w.sells(endpoint, model) || w.matches(endpoint, model, at) {
			continue
		}
		u := at.UTC()
		now := u.Hour()*60 + u.Minute()
		for _, p := range w.Peaks {
			if from, to, err := span(p); err == nil && now >= from && now < to {
				return time.Date(u.Year(), u.Month(), u.Day(), 0, to, 0, 0, time.UTC), true
			}
		}
	}
	return time.Time{}, false
}

// Multiplier is the fraction of the peak price model costs at at: the
// cheapest window that applies, 1 when none does.
func (t Table) Multiplier(endpoint, model string, at time.Time) float64 {
	best := 1.0
	for _, w := range t {
		if w.matches(endpoint, model, at) && w.Multiplier < best {
			best = w.Multiplier
		}
	}
	return best
}

// Covers reports whether any window, current or expired, names model at
// endpoint: "no discount for this model" and "this model's discount has
// ended" are different answers.
func (t Table) Covers(endpoint, model string) bool {
	return slices.ContainsFunc(t, func(w Window) bool { return w.sells(endpoint, model) })
}

// Plan is when to start.
type Plan struct {
	Start time.Time
	// Multiplier is the average price fraction over the estimated run if
	// it starts at Start; Now is the same for starting immediately.
	Multiplier, Now float64
}

// Wait is how long until Start, from now.
func (p Plan) Wait(now time.Time) time.Duration { return max(p.Start.Sub(now), 0) }

// step is the resolution the plan works at: windows are set in minutes.
const step = time.Minute

// Schedule picks when to start a run of length est so that it finishes by
// deadline at the lowest average price, the earliest such start on a tie.
// A deadline that leaves no room — already past, or closer than est — is
// "start now": the deadline wins over the discount, always.
func (t Table) Schedule(endpoint, model string, now, deadline time.Time, est time.Duration) Plan {
	now = now.Truncate(step)
	// The run's length in whole minutes, rounded up: rounded down, a run
	// of 4h0m30s was planned to finish half a minute past the deadline.
	n := max(int((est+step-1)/step), 1)
	// Every candidate start, a minute apart, up to the last one that still
	// finishes by the deadline; a deadline days away is capped at a week.
	starts := 0
	if latest := deadline.Add(-time.Duration(n) * step); latest.After(now) {
		starts = int(latest.Sub(now) / step)
	}
	starts = min(starts, 7*24*60)
	// The price of each minute once, then a sliding sum over the run's
	// length: the plan is the start whose run costs least on average.
	price := make([]float64, starts+n)
	for i := range price {
		price[i] = t.Multiplier(endpoint, model, now.Add(time.Duration(i)*step))
	}
	sum := 0.0
	for _, m := range price[:n] {
		sum += m
	}
	p := Plan{Start: now, Now: sum / float64(n)}
	p.Multiplier = p.Now
	for i := 1; i <= starts; i++ {
		sum += price[i+n-1] - price[i-1]
		if m := sum / float64(n); m < p.Multiplier-1e-9 {
			p.Start, p.Multiplier = now.Add(time.Duration(i)*step), m
		}
	}
	return p
}
