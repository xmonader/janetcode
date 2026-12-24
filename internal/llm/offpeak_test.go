package llm

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/offpeak"
)

// deepseek-v4-pro's peak rates as the rate table lists them.
var proPeak = Price{Input: 1.32, Output: 3.96, CacheRead: 0.044, TimeOfDay: true}

func setClock(t *testing.T, at time.Time) {
	old := offpeak.Now
	offpeak.Now = func() time.Time { return at }
	t.Cleanup(func() { offpeak.Now = old })
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAnOffPeakCallCostsHalf(t *testing.T) {
	const ds = "https://api.deepseek.com/v1"
	peak := Usage{InputTokens: 1e6, OutputTokens: 1e6, CacheReadTokens: 1e6}
	off := peak
	setClock(t, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	peak.MarkOffPeak(ds, "deepseek-v4-pro")
	setClock(t, time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	off.MarkOffPeak(ds, "deepseek-v4-pro")

	// The clock has moved on: the figures must not.
	setClock(t, time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC))
	full := 1.32 + 3.96 + 0.044
	if got, _ := peak.Cost(&proPeak); !near(got, full) {
		t.Errorf("peak call: %v", got)
	}
	if got, _ := off.Cost(&proPeak); !near(got, full/2) {
		t.Errorf("off-peak call: %v", got)
	}
	// A total of both, and of both after a trip through a session log.
	var sum Usage
	sum.Add(peak)
	b, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	var back Usage
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	sum.Add(back)
	if got, _ := sum.Cost(&proPeak); !near(got, full*1.5) {
		t.Errorf("total: %v", got)
	}
	if got, _ := sum.CallCost(&proPeak); !near(got, full*1.5) {
		t.Errorf("by call: %v", got)
	}
}

// The user's own rate is charged as written, and a figure the provider
// reported stands.
func TestAWrittenRateIsNotDiscounted(t *testing.T) {
	setClock(t, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	u := Usage{InputTokens: 1e6}
	u.MarkOffPeak("https://api.deepseek.com/v1", "deepseek-flash")
	var mine Price
	if err := json.Unmarshal([]byte(`{"input": 2}`), &mine); err != nil {
		t.Fatal(err)
	}
	if got, _ := u.Cost(&mine); got != 2 {
		t.Errorf("written rate: %v", got)
	}
	u.CostUSD = 7
	if got, _ := u.Cost(&proPeak); got != 7 {
		t.Errorf("reported cost: %v", got)
	}
}

func TestABrokerCallIsNotMarked(t *testing.T) {
	setClock(t, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	u := Usage{InputTokens: 1000}
	u.MarkOffPeak("https://openrouter.ai/api/v1", "deepseek/deepseek-v4-pro")
	if u.OffPeak != (OffPeakTokens{}) {
		t.Errorf("marked: %+v", u.OffPeak)
	}
}
