package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// The context meter (config context_meter) is a FreeHand idea: after
// every tool step the model reads one line saying how big its context
// is, what the session has cost and how long the turn has run, so it
// can pace itself instead of learning the size of its context only when
// compaction fires. The line follows the step's tool results as a text
// block of its own: not in the system prompt, which keeps the cached
// prefix of every request intact, and not inside a result, whose text
// read dedup compares word for word.

// SetContextMeter turns the meter on or off for the steps that follow
// (/config context_meter).
func (a *Agent) SetContextMeter(on bool) {
	a.featMu.Lock()
	a.ContextMeter = on
	a.featMu.Unlock()
}

// ContextMeterOn is ContextMeter, safe to read while a turn runs.
func (a *Agent) ContextMeterOn() bool {
	a.featMu.RLock()
	defer a.featMu.RUnlock()
	return a.ContextMeter
}

// appendMeter adds the meter line to the message carrying a step's
// results. The context figure counts those results too: they are in the
// next request.
func (a *Agent) appendMeter(tr *llm.Message) {
	if len(tr.Blocks) == 0 || !a.ContextMeterOn() {
		return
	}
	ctxTokens := a.EstimateTokens() + messageTokens(*tr)
	usd, _, _, known := a.SessionCost()
	line := meterLine(a.stepN, ctxTokens, a.Settings().EffectiveWindow(), usd, known, time.Since(a.turnStart))
	tr.Blocks = append(tr.Blocks, llm.Block{Type: llm.BlockText, Text: line, Synthetic: true})
}

// meterLine renders the meter. A window of zero (unknown) and a cost the
// session cannot price are left out rather than shown as zero.
func meterLine(step, ctxTokens, window int, usd float64, costKnown bool, elapsed time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[harness] step %d | context %s", step, textfmt.Tokens(ctxTokens))
	if window > 0 {
		fmt.Fprintf(&b, " of %s tokens (%d%%)", textfmt.Tokens(window), ctxTokens*100/window)
	} else {
		b.WriteString(" tokens")
	}
	if costKnown {
		fmt.Fprintf(&b, " | $%.2f so far", usd)
	}
	fmt.Fprintf(&b, " | %.1f min into this turn", elapsed.Minutes())
	return b.String()
}
