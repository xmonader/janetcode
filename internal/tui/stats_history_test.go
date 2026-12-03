package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
)

// writeHistSession drops a session log for cwd with one assistant call
// today, in the on-disk shape.
func writeHistSession(t *testing.T, dir, id, cwd, model, usage string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	body := fmt.Sprintf(`{"type":"meta","meta":{"id":%q,"cwd":%q,"provider":"p","model":%q,"created":%q}}`+"\n"+
		`{"type":"event","seq":1,"at":%q,"t":"turn/start","turn":1}`+"\n"+
		`{"type":"event","seq":2,"at":%q,"t":"assistant/message","turn":1,"model":%q,"usage":%s}`+"\n",
		id, cwd, model, at, at, at, model, usage)
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runHist starts /stats history, checks the loading state, then delivers
// the answer the command produces.
func runHist(t *testing.T, h *harness, line string) {
	t.Helper()
	cmd := h.m.command(line)
	if cmd == nil {
		t.Fatalf("%s started nothing", line)
	}
	if h.m.status != statsHistLoading || !h.m.statsBusy {
		t.Fatalf("no loading state while reading: status=%q busy=%v", h.m.status, h.m.statsBusy)
	}
	h.update(cmd())
	if h.m.statsBusy || h.m.status == statsHistLoading {
		t.Fatalf("loading state left behind: status=%q busy=%v", h.m.status, h.m.statsBusy)
	}
}

func histHarness(t *testing.T) (*harness, string) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newHarness(t)
	return h, dirOf(h.m.opts.Session)
}

func TestStatsHistoryTotalsSavedSessions(t *testing.T) {
	h, dir := histHarness(t)
	cwd := h.m.opts.Cwd
	writeHistSession(t, dir, "20261203-100000-aaaaaa", cwd, "reported-model", `{"input_tokens":1500,"output_tokens":250,"cost_usd":0.25}`)
	writeHistSession(t, dir, "20261203-110000-bbbbbb", cwd, "no-price-model", `{"input_tokens":2000,"output_tokens":100}`)
	writeHistSession(t, dir, "20261203-120000-cccccc", "/somewhere/else", "reported-model", `{"input_tokens":9000000,"output_tokens":1,"cost_usd":1}`)
	runHist(t, h, "/stats history")
	v := plain(h.m.View())
	for _, want := range []string{"usage history · this folder · 2 saved sessions", "per day (last 14 days)", "per month", time.Now().Format("2006-01-02"), "3.5k", "unpriced", "$0.25"} {
		if !strings.Contains(v, want) {
			t.Errorf("history lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "9.0M") {
		t.Errorf("another folder's session leaked into this folder's history:\n%s", v)
	}
	runHist(t, h, "/stats history all")
	if v := plain(h.m.View()); !strings.Contains(v, "all folders · 3 saved sessions") || !strings.Contains(v, "9.0M") {
		t.Errorf("/stats history all should include every folder:\n%s", v)
	}
}

func TestStatsHistoryMarksEstimatedCost(t *testing.T) {
	h, dir := histHarness(t)
	h.m.opts.Agent.UpdateSettings(func(s *agent.Settings) { s.Price = &llm.Price{Input: 1, Output: 2} })
	cur := h.m.opts.Agent.Settings().Model
	writeHistSession(t, dir, "20261203-100000-aaaaaa", h.m.opts.Cwd, cur, `{"input_tokens":1000000,"output_tokens":1000000}`)
	runHist(t, h, "/stats history")
	if v := plain(h.m.View()); !strings.Contains(v, "$3.00 est.") {
		t.Fatalf("a table-priced cost must say est.:\n%s", v)
	}
}

func TestStatsHistoryEmptyAndBadArgs(t *testing.T) {
	h, _ := histHarness(t)
	runHist(t, h, "/stats history")
	if v := plain(h.m.View()); !strings.Contains(v, "no recorded usage yet") {
		t.Fatalf("empty history:\n%s", v)
	}
	if cmd := h.m.command("/stats history nonsense"); cmd != nil {
		t.Fatal("a bad argument must not start a read")
	}
	h.m.refresh(false)
	if v := plain(h.m.View()); !strings.Contains(v, "use /stats history [all]") {
		t.Fatalf("bad argument gave no usage:\n%s", v)
	}
	if cmd := h.m.command("/stats bogus"); cmd != nil || h.m.statsBusy {
		t.Fatal("/stats bogus must not start a read")
	}
}

func TestStatsHistoryIgnoresASecondRequestWhileLoading(t *testing.T) {
	h, _ := histHarness(t)
	if cmd := h.m.command("/stats history"); cmd == nil {
		t.Fatal("first request should start")
	}
	if cmd := h.m.command("/stats history"); cmd != nil {
		t.Fatal("a second request while one is loading must not start another read")
	}
	if !strings.Contains(h.m.status, "still loading") {
		t.Fatalf("status = %q", h.m.status)
	}
}

func TestPlainStatsStillWorks(t *testing.T) {
	h, _ := histHarness(t)
	if cmd := h.m.command("/stats"); cmd != nil {
		t.Fatal("plain /stats is synchronous")
	}
	if v := plain(h.m.View()); !strings.Contains(v, "tokens ·") {
		t.Fatalf("/stats output missing:\n%s", v)
	}
}
