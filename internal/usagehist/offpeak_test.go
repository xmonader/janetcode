package usagehist

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// History prices each call at the rate its own log line records.
func TestHistoryKeepsTheOffPeakRate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	log := `{"t":"usage","at":"2026-12-24T09:00:00Z","model":"m","usage":{"output_tokens":1000000}}
{"t":"usage","at":"2026-12-24T10:00:00Z","model":"m","usage":{"output_tokens":1000000,"off_peak":{"output":1000000}}}
`
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	agg, err := ScanFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b := Bucket{Models: map[string]*ModelDay{}}
	for _, d := range agg.Days {
		b.add(d)
	}
	got := b.Cost(func(string) *llm.Price { return &llm.Price{Output: 4, TimeOfDay: true} })
	if got.USD != 6 {
		t.Errorf("cost = %v, want 4 at peak and 2 off-peak", got.USD)
	}
}
