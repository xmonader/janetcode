package quota

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Warn levels, in percent used.
const (
	warnAt     = 80
	warnHardAt = 95
)

// Text is the reports as /usage prints them.
func Text(reports []Report, now time.Time) string {
	var sb strings.Builder
	for _, r := range reports {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(r.Provider)
		if r.Plan != "" {
			sb.WriteString(" (" + r.Plan + " plan)")
		}
		if r.Err != nil {
			sb.WriteString(": " + r.Err.Error())
			continue
		}
		for _, w := range r.Windows {
			used := math.Floor(w.Used)
			fmt.Fprintf(&sb, "\n  %-18s %3.0f%% used, %3.0f%% left%s", w.Name, used, 100-used, resets(w.Resets, now))
		}
		for _, b := range r.Balances {
			label := b.Label
			if label == "" {
				label = "balance"
			}
			fmt.Fprintf(&sb, "\n  %-18s %s", label, money(b))
		}
		if r.Exhausted {
			sb.WriteString("\n  the balance is used up: top up to keep calling")
		}
		for _, n := range r.Notes {
			sb.WriteString("\n  " + n)
		}
	}
	return sb.String()
}

func money(b Balance) string {
	switch strings.ToUpper(b.Currency) {
	case "USD":
		if v, neg := strings.CutPrefix(b.Amount, "-"); neg {
			return "-$" + v
		}
		return "$" + b.Amount
	case "CNY":
		return "¥" + b.Amount
	}
	return b.Amount + " " + b.Currency
}

// resets is " · resets in 4h 12m (Mon 14:06)", or nothing for an unknown
// or past time.
func resets(at, now time.Time) string {
	left := at.Sub(now)
	if at.IsZero() || left <= 0 {
		return ""
	}
	return " · resets in " + until(left) + " (" + at.Local().Format("Jan 2 15:04") + ")"
}

func until(d time.Duration) string {
	m := int(d.Minutes())
	switch {
	case m >= 24*60:
		return fmt.Sprintf("%dd %dh", m/(24*60), m%(24*60)/60)
	case m >= 60:
		return fmt.Sprintf("%dh %dm", m/60, m%60)
	}
	return fmt.Sprintf("%dm", max(m, 1))
}

// Chip is the status line's few words: the fullest window, or else the
// balance. High is set from the first warn level up.
func (r Report) Chip() (text string, high bool) {
	if r.Err != nil {
		return "", false
	}
	var full *Window
	for i := range r.Windows {
		if full == nil || r.Windows[i].Used > full.Used {
			full = &r.Windows[i]
		}
	}
	switch {
	case r.Exhausted:
		return "balance used up", true
	case full != nil:
		return fmt.Sprintf("%s %.0f%% used", full.Short, math.Floor(full.Used)), full.Used >= warnAt
	case len(r.Balances) > 0:
		return money(r.Balances[0]) + " left", false
	}
	return "", false
}

// Warner remembers what was warned about, so each window warns once at
// 80% and once at 95%.
type Warner struct {
	said map[string]warned
}

type warned struct {
	level  int
	resets time.Time
}

// Warnings is the lines r newly calls for. A window is a new one once the
// reset it warned under has passed, or its use has dropped below 80%.
func (w *Warner) Warnings(r Report, now time.Time) []string {
	if r.Err != nil {
		return nil
	}
	if w.said == nil {
		w.said = map[string]warned{}
	}
	var out []string
	check := func(name string, level int, reset time.Time, line string) {
		k := r.Provider + "\x00" + name
		old := w.said[k]
		if level == 0 || (!old.resets.IsZero() && !now.Before(old.resets)) {
			delete(w.said, k)
			old = warned{}
		}
		if level > old.level {
			if old.level == 0 {
				old.resets = reset
			}
			w.said[k] = warned{level, old.resets}
			out = append(out, line)
		}
	}
	for _, win := range r.Windows {
		level := 0
		switch {
		case win.Used >= warnHardAt:
			level = warnHardAt
		case win.Used >= warnAt:
			level = warnAt
		}
		check(win.Name, level, win.Resets, fmt.Sprintf("%s: %.0f%% of the %s limit is used%s",
			r.Provider, math.Floor(win.Used), win.Name, resets(win.Resets, now)))
	}
	level := 0
	if r.Exhausted {
		level = 100
	}
	check("balance", level, time.Time{}, r.Provider+": the balance is used up")
	return out
}
