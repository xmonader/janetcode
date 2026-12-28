package tui

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/evidence"
)

// A verified turn ends on one line; anything less keeps every line it had.
func TestGoodEndingIsOneLine(t *testing.T) {
	const checkpoint = "checkpoint t1·7aed40f · 3 paths changed · /checkpoints compares, exports or restores it"
	passed := &evidence.Report{Status: evidence.Passed, Checks: []evidence.Check{{Command: "go test"}}}
	stale := &evidence.Report{Status: evidence.Passed, Stale: true, Checks: passed.Checks}
	for name, c := range map[string]struct {
		verdict, notice string
		report          *evidence.Report
		calm            bool
		entries         int
	}{
		"verified":              {"✓ verified: tests passed", checkpoint, passed, true, 1},
		"plain mode":            {"✓ verified: tests passed", checkpoint, passed, false, 3},
		"unverified":            {"⚠ unverified: nothing ran", checkpoint, nil, true, 2},
		"stale evidence":        {"✓ verified: tests passed", checkpoint, stale, true, 3},
		"incomplete checkpoint": {"✓ verified: tests passed", strings.Replace(checkpoint, "changed", "changed · incomplete", 1), passed, true, 2},
	} {
		tr := newTranscriptStyled("dark", defaultStyles())
		tr.calm = c.calm
		tr.apply(agent.Event{Kind: agent.EvVerdict, Text: c.verdict, Evidence: c.report})
		tr.apply(agent.Event{Kind: agent.EvNotice, Text: c.notice})
		if len(tr.entries) != c.entries {
			t.Errorf("%s: %d lines, want %d", name, len(tr.entries), c.entries)
		}
		if said := strings.HasSuffix(tr.entries[0].text, "/undo takes it back"); said != (name == "verified") {
			t.Errorf("%s: verdict reads %q", name, tr.entries[0].text)
		}
	}
}
