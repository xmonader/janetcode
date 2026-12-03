package usagehist

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
)

// writeSession writes a session log in the on-disk shape: a meta line,
// then events. Each event is (local time, type, extra JSON fields).
func writeSession(t *testing.T, dir, id, cwd, model string, events ...[3]string) string {
	t.Helper()
	var sb strings.Builder
	fmt.Fprintf(&sb, `{"type":"meta","meta":{"id":%q,"cwd":%q,"provider":"p","model":%q,"created":"2026-01-01T00:00:00Z"}}`+"\n", id, cwd, model)
	for i, e := range events {
		at, err := time.ParseInLocation("2006-01-02 15:04", e[0], time.Local)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sb, `{"type":"event","seq":%d,"at":%q,"t":%q%s}`+"\n", i+1, at.UTC().Format(time.RFC3339Nano), e[1], e[2])
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	usageReported   = `,"model":"m1","usage":{"input_tokens":1000,"output_tokens":100,"cost_usd":0.5}`
	usageUnreported = `,"model":"m2","usage":{"input_tokens":2000000,"output_tokens":1000000}`
)

var now = time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)

func price(model string) *llm.Price {
	if model == "m2" {
		return &llm.Price{Input: 1, Output: 2}
	}
	return nil
}

func TestLoadTotalsPerDayAndMonth(t *testing.T) {
	dir := t.TempDir()
	writeSession(t, dir, "20261203-100000-aaaaaa", "/p", "m1",
		[3]string{"2026-12-03 10:00", "turn/start", ""},
		[3]string{"2026-12-03 10:00", "user/message", `,"message":{"role":"user","blocks":[]}`},
		[3]string{"2026-12-03 10:01", "assistant/message", usageReported},
		[3]string{"2026-12-03 10:02", "usage", usageUnreported},
		[3]string{"2026-12-03 10:03", "tool/result", `,"output":"big"`},
	)
	writeSession(t, dir, "20261120-100000-bbbbbb", "/p", "m1",
		[3]string{"2026-11-20 09:00", "turn/start", ""},
		[3]string{"2026-11-20 09:00", "turn/start", ""},
		[3]string{"2026-11-20 09:01", "assistant/message", usageReported},
		[3]string{"2026-12-02 09:01", "assistant/message", usageReported},
	)
	rep, err := Load(context.Background(), dir, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 2 || rep.Scanned != 2 {
		t.Fatalf("files=%d scanned=%d, want 2 and 2", rep.Files, rep.Scanned)
	}
	if len(rep.Days) != 3 || rep.Days[0].Key != "2026-12-03" || rep.Days[1].Key != "2026-12-02" || rep.Days[2].Key != "2026-11-20" {
		t.Fatalf("days = %+v", rep.Days)
	}
	d := rep.Days[0]
	if d.Sessions != 1 || d.Turns != 1 || d.Messages != 1 || d.Usage.InputTokens != 2001000 || d.Usage.OutputTokens != 1000100 {
		t.Fatalf("12-03 = %+v", d)
	}
	// Reported 0.5 exact, plus 2M in * $1 + 1M out * $2 = $4 estimated.
	c := d.Cost(price)
	if c.USD != 4.5 || !c.Estimated || c.Unpriced {
		t.Fatalf("cost = %+v, want 4.5 estimated", c)
	}
	if len(rep.Months) != 2 || rep.Months[0].Key != "2026-12" || rep.Months[1].Key != "2026-11" {
		t.Fatalf("months = %+v", rep.Months)
	}
	// The November session also has a December event: it counts once in
	// each month, and December has two sessions.
	if rep.Months[0].Sessions != 2 || rep.Months[1].Sessions != 1 || rep.Months[1].Turns != 2 {
		t.Fatalf("months = %+v", rep.Months)
	}
	if got := rep.Months[1].Cost(price); got.USD != 0.5 || got.Estimated {
		t.Fatalf("a month of reported costs is exact: %+v", got)
	}
}

func TestCostMarksUnpricedAndFallsBackToSessionModel(t *testing.T) {
	dir := t.TempDir()
	writeSession(t, dir, "20261203-100000-cccccc", "/p", "mystery",
		[3]string{"2026-12-03 10:01", "assistant/message", `,"usage":{"input_tokens":10,"output_tokens":5}`},
	)
	rep, err := Load(context.Background(), dir, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	b := rep.Days[0]
	if _, ok := b.Models["mystery"]; !ok {
		t.Fatalf("a call without a model should take the session's: %+v", b.Models)
	}
	if c := b.Cost(price); !c.Unpriced || c.USD != 0 || c.Estimated {
		t.Fatalf("cost = %+v, want unpriced", c)
	}
}

func TestLoadFiltersByCwdAndDayWindow(t *testing.T) {
	dir := t.TempDir()
	writeSession(t, dir, "20261203-100000-aaaaaa", "/mine", "m1", [3]string{"2026-12-03 10:01", "assistant/message", usageReported})
	writeSession(t, dir, "20261203-110000-bbbbbb", "/other", "m1", [3]string{"2026-12-03 11:01", "assistant/message", usageReported})
	writeSession(t, dir, "20261101-110000-cccccc", "/mine", "m1", [3]string{"2026-11-01 11:01", "assistant/message", usageReported})
	rep, err := Load(context.Background(), dir, "/mine", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files != 2 || rep.Days[0].Usage.InputTokens != 1000 {
		t.Fatalf("cwd filter: files=%d days=%+v", rep.Files, rep.Days)
	}
	if len(rep.Days) != 1 {
		t.Fatalf("a day older than 14 should not be in the day list: %+v", rep.Days)
	}
	if len(rep.Months) != 2 {
		t.Fatalf("it still counts in its month: %+v", rep.Months)
	}
}

func TestCacheReusedUntilFileChanges(t *testing.T) {
	dir, cache := t.TempDir(), filepath.Join(t.TempDir(), "sub", "hist.json")
	p := writeSession(t, dir, "20261203-100000-aaaaaa", "/p", "m1", [3]string{"2026-12-03 10:01", "assistant/message", usageReported})
	writeSession(t, dir, "20261202-100000-bbbbbb", "/p", "m1", [3]string{"2026-12-02 10:01", "assistant/message", usageReported})
	first, err := Load(context.Background(), dir, "", cache, now)
	if err != nil || first.Scanned != 2 {
		t.Fatalf("first run: %v scanned=%d", err, first.Scanned)
	}
	second, _ := Load(context.Background(), dir, "", cache, now)
	if second.Scanned != 0 || second.Days[0].Usage.InputTokens != 1000 {
		t.Fatalf("second run should read nothing: scanned=%d", second.Scanned)
	}
	// The live session grows: only it is read again.
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	at := time.Date(2026, 12, 3, 11, 0, 0, 0, time.Local).UTC().Format(time.RFC3339Nano)
	fmt.Fprintf(f, `{"type":"event","seq":9,"at":%q,"t":"assistant/message"%s}`+"\n", at, usageReported)
	f.Close()
	third, _ := Load(context.Background(), dir, "", cache, now)
	if third.Scanned != 1 || third.Days[0].Usage.InputTokens != 2000 {
		t.Fatalf("third run: scanned=%d in=%d", third.Scanned, third.Days[0].Usage.InputTokens)
	}
	// A deleted session drops out, and a corrupt cache is rebuilt.
	os.Remove(p)
	fourth, _ := Load(context.Background(), dir, "", cache, now)
	if fourth.Files != 1 || fourth.Scanned != 0 {
		t.Fatalf("fourth run: files=%d scanned=%d", fourth.Files, fourth.Scanned)
	}
	os.WriteFile(cache, []byte("not json"), 0o600)
	fifth, err := Load(context.Background(), dir, "", cache, now)
	if err != nil || fifth.Scanned != 1 {
		t.Fatalf("corrupt cache: %v scanned=%d", err, fifth.Scanned)
	}
}

func TestScanSkipsTornAndGarbageLines(t *testing.T) {
	dir := t.TempDir()
	p := writeSession(t, dir, "20261203-100000-aaaaaa", "/p", "m1", [3]string{"2026-12-03 10:01", "assistant/message", usageReported})
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("garbage\n" + `{"type":"event","seq":3,"at":"2026-12-03T10:`)
	f.Close()
	agg, err := ScanFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if agg.Cwd != "/p" || len(agg.Days) != 1 {
		t.Fatalf("agg = %+v", agg)
	}
}

func TestLoadStopsWhenCancelledAndMissingDirIsEmpty(t *testing.T) {
	dir := t.TempDir()
	writeSession(t, dir, "20261203-100000-aaaaaa", "/p", "m1", [3]string{"2026-12-03 10:01", "assistant/message", usageReported})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep, err := Load(ctx, dir, "", "", now)
	if err != nil || !rep.Partial || rep.Files != 0 {
		t.Fatalf("cancelled: err=%v %+v", err, rep)
	}
	rep, err = Load(context.Background(), filepath.Join(dir, "nope"), "", "", now)
	if err != nil || rep.Files != 0 {
		t.Fatalf("missing dir: %v %+v", err, rep)
	}
}
