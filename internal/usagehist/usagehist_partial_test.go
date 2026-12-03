package usagehist

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A line past the reader's limit stops the scan. What was counted so far
// is returned, marked partial, and is not cached as if it were the whole
// file.
func TestTooLongLineMakesScanPartialAndUncached(t *testing.T) {
	old := maxLine
	maxLine = 128 * 1024
	defer func() { maxLine = old }()

	dir, cache := t.TempDir(), filepath.Join(t.TempDir(), "hist.json")
	p := writeSession(t, dir, "20261203-100000-aaaaaa", "/p", "m1", [3]string{"2026-12-03 10:01", "assistant/message", usageReported})
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"event","seq":5,"t":"tool/result","text":"` + strings.Repeat("x", 3*maxLine) + `"}` + "\n")
	f.Close()

	agg, err := ScanFile(p)
	if err != nil || !agg.Partial {
		t.Fatalf("agg.Partial=%v err=%v, want a partial result", agg.Partial, err)
	}
	if got := agg.Days["2026-12-03"].Models["m1"].Usage.InputTokens; got != 1000 {
		t.Fatalf("counted input = %d before the long line, want 1000", got)
	}

	rep, err := Load(context.Background(), dir, "", cache, now)
	if err != nil || !rep.Partial || rep.Scanned != 1 {
		t.Fatalf("first load: %v partial=%v scanned=%d", err, rep.Partial, rep.Scanned)
	}
	again, _ := Load(context.Background(), dir, "", cache, now)
	if again.Scanned != 1 {
		t.Fatalf("a truncated total was cached: second load scanned %d, want 1", again.Scanned)
	}
}
