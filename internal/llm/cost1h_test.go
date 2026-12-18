package llm

import (
	"math"
	"testing"
)

func TestCostOneHourCacheWrites(t *testing.T) {
	p := &Price{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 3.75}
	u := Usage{CacheWriteTokens: 2_000_000, CacheWrite1hTokens: 1_000_000}
	got, _ := u.Cost(p)
	if want := 3.75 + 6.0; math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %v want %v", got, want)
	}
	if got, _ := (Usage{CacheWriteTokens: 1_000_000}).Cost(p); math.Abs(got-3.75) > 1e-9 {
		t.Fatalf("5m unchanged: %v", got)
	}
	var s Usage
	s.Add(u)
	s.Add(u)
	if s.CacheWrite1hTokens != 2_000_000 {
		t.Fatalf("Add: %+v", s)
	}
}
