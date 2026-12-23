package numclaim

import "testing"

// An arrow leads to a result; only a bare comparison makes a bound.
func TestAnArrowIsNoBound(t *testing.T) {
	for s, want := range map[string]int{
		"The p99 latency went 800 ms -> 12 ms.": 2,
		"The p99 latency => 12 ms.":             1,
		"The p99 latency is > 12 ms.":           0,
		"The p99 latency is <= 12 ms.":          0,
	} {
		if got := fromSentence(s); len(got) != want {
			t.Errorf("%q: %+v, want %d claims", s, got, want)
		}
	}
}
