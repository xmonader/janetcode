package agent

import (
	"fmt"
	"strings"
	"testing"
)

func failingLog(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "=== RUN   TestCase%d\n--- PASS: TestCase%d (0.00s)\n", i, i)
		if i == n/2 {
			b.WriteString("--- FAIL: TestMiddle (0.01s)\n    mid_test.go:42: want 3, got 4\n")
		}
	}
	b.WriteString("FAIL\nexit status 1\n[exit code 1]")
	return b.String()
}

func TestFailExcerptKeepsTheFailureAndArchivesTheLog(t *testing.T) {
	log := failingLog(200)
	if len(log) < failExcerptMin || len(log) > failExcerptMax {
		t.Fatalf("fixture size %d", len(log))
	}
	a := &Agent{Archive: NewArchive(t.TempDir())}
	out := a.stash("t1", "bash", "go test ./...", log)
	for _, want := range []string{"failure excerpt", "--- FAIL: TestMiddle", "want 3, got 4", "[exit code 1]", "exit code 1", "ctx-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if len(out) > failExcerptCap+1500 {
		t.Errorf("excerpt too long: %d", len(out))
	}
	if id := archiveNoteID(out); id != "ctx-1" {
		t.Errorf("archiveNoteID = %q", id)
	}
	_, body, err := a.Archive.Get("ctx-1")
	if err != nil || !strings.Contains(body, "TestCase0") {
		t.Fatalf("archive: %v", err)
	}
}

func TestFailExcerptBounds(t *testing.T) {
	log := failingLog(200)
	cases := map[string]struct {
		name, out string
		off       bool
		excerpt   bool
	}{
		"small":      {"bash", "FAIL: x\n", false, false},
		"no signal":  {"bash", strings.Repeat("all fine here\n", 600), false, false},
		"too large":  {"bash", failingLog(3000), false, false},
		"other tool": {"grep", log, false, false},
		"switched":   {"bash", log, true, false},
		"failing":    {"bash", log, false, true},
	}
	for name, c := range cases {
		a := &Agent{Archive: NewArchive(t.TempDir()), Off: map[string]bool{"failexcerpt": c.off}}
		got := strings.HasPrefix(a.stash("t", c.name, "cmd", c.out), "[failure excerpt")
		if got != c.excerpt {
			t.Errorf("%s: excerpt = %v, want %v", name, got, c.excerpt)
		}
	}
}

// Printing source is not a failing run, whatever words the source holds.
func TestFailExcerptLeavesPrintedSourceAlone(t *testing.T) {
	src := strings.Repeat("static void save(void) { die(\"I/O error: %s\"); assert(x); }\n", 100)
	for cmd, excerpt := range map[string]bool{
		"sed -n '700,810p' gram.c; echo ===; sed -n '840,910p' gram.c": false,
		"cd src && cat a.c | head -200":                                false,
		"git show ce6ba34:gram.c | sed -n '330,360p'":                  false,
		"git -C repo diff HEAD~1":                                      false,
		"git log -p -3":                                                false,
		"cat src/log.go results_test.go":                               false,
		"sed -n 1,200p internal/output.go":                             false,
		"grep -rn output internal/":                                    false,
		"grep -n FAIL build.log":                                       true,
		"cat build.log.1":                                              true,
		"cat test-output":                                              true,
		"find . -name go.mod -execdir go test ./... +":                 true,
		"cat build.log":                                                true,
		"make 2>&1 | tail -100":                                        true,
		"cat a.c; go test ./...":                                       true,
		"git commit -m x":                                              true,
	} {
		a := &Agent{Archive: NewArchive(t.TempDir())}
		if got := strings.HasPrefix(a.stash("t", "bash", cmd, src), "[failure excerpt"); got != excerpt {
			t.Errorf("%q: excerpt = %v, want %v", cmd, got, excerpt)
		}
	}
	a := &Agent{Archive: NewArchive(t.TempDir())}
	if out := a.stash("t", "bash", "cat a.c missing.c", src+"cat: missing.c: No such file\n[exit code 1]"); !strings.HasPrefix(out, "[failure excerpt") {
		t.Error("a printer that failed lost its excerpt")
	}
}
