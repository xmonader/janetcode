package agent

import (
	"fmt"
	"time"

	"github.com/xmonader/janetcode/internal/textfmt"
)

// Cold prune (config cold_prune): Prune rewrites old messages, which costs
// the cached prefix, so it otherwise runs only on the way to compaction.
// Once the cache has expired there is nothing left to lose, so a turn that
// starts after that long (idle, or a session resumed later) trims first.
// Off by default: its effect on answers is unmeasured.

// coldPruneMinTokens is the least the trim must reclaim to be worth
// changing what the model sees.
const coldPruneMinTokens = 16_000

// SetColdPrune turns the cold prune on or off (/config cold_prune).
func (a *Agent) SetColdPrune(on bool) {
	a.featMu.Lock()
	a.ColdPrune = on
	a.featMu.Unlock()
}

// ColdPruneOn is ColdPrune, safe to read while a turn runs.
func (a *Agent) ColdPruneOn() bool {
	a.featMu.RLock()
	defer a.featMu.RUnlock()
	return a.ColdPrune && !a.Off["prune"] && a.Archive != nil
}

// coldPrunable is about how many tokens Prune would take out, found by
// running it on a copy with no archive.
func (a *Agent) coldPrunable() int {
	tmp := &Agent{Messages: a.MessagesSnapshot(), Tools: a.Tools}
	before := 0
	for _, m := range tmp.Messages {
		before += messageTokens(m)
	}
	tmp.Prune()
	after := 0
	for _, m := range tmp.Messages {
		after += messageTokens(m)
	}
	return before - after
}

// coldPrune runs at the start of a turn, before its message is appended.
// Every result it takes out is archived for expand_output.
func (a *Agent) coldPrune(now time.Time, emit func(Event)) {
	if !a.ColdPruneOn() {
		return
	}
	idle, cold := a.cacheCold(now)
	if !cold {
		return
	}
	saved := a.coldPrunable()
	if saved < coldPruneMinTokens {
		return
	}
	// The cache is gone either way: leave the ledger to charge the miss to
	// the idle time rather than hide it behind this rewrite.
	rewritten := a.historyRewritten
	if a.prune(true) == 0 {
		return
	}
	a.historyRewritten = rewritten
	a.syncSurface()
	if emit != nil {
		emit(Event{Kind: EvNotice, Text: fmt.Sprintf(
			"the prompt cache had expired (idle %s): trimmed old tool results, about %s tokens; expand_output reads the originals",
			textfmt.Duration(idle.Round(time.Minute)), textfmt.Tokens(saved))})
	}
}
