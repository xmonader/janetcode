package agent

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// A task's usage delta keeps the one-hour part of its cache writes, so the
// delta is priced at the one-hour rate like the call it came from.
func TestUsageDeltasKeepOneHourCacheWrites(t *testing.T) {
	before := llm.Usage{CacheWriteTokens: 100, CacheWrite1hTokens: 40}
	now := llm.Usage{CacheWriteTokens: 300, CacheWrite1hTokens: 140}
	if got := usageSince(before, now); got.CacheWriteTokens != 200 || got.CacheWrite1hTokens != 100 {
		t.Fatalf("usageSince = %+v, want 200 writes of which 100 one-hour", got)
	}
	m := ModelUsage{Usage: now}.Since(ModelUsage{Usage: before})
	if m.Usage.CacheWrite1hTokens != 100 {
		t.Fatalf("Since kept %d one-hour writes, want 100", m.Usage.CacheWrite1hTokens)
	}
}
