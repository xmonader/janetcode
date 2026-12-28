package tui

import (
	"strings"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/evidence"
	"github.com/xmonader/janetcode/internal/present"
)

// A turn that ended well says so on one line. The evidence line and the
// checkpoint notice under a verified verdict repeated it; both stay in the
// session log, /proof and /checkpoints. Anything short of that case is shown
// as it arrives.

// addsNothing reports an evidence line that only repeats a passing verdict.
func addsNothing(ev agent.Event) bool {
	r := ev.Evidence
	return !ev.IsError && present.VerdictTone(ev.Text) == present.ToneOK &&
		r != nil && r.Status == evidence.Passed && !r.Stale && !r.Blocks
}

// takesBack folds the notice of a complete checkpoint into the verified
// verdict above it, as the one thing it tells a reader there: the change can
// be undone. It reports whether it did.
func (t *transcript) takesBack(notice string) bool {
	if !strings.HasPrefix(notice, "checkpoint ") ||
		!strings.HasSuffix(notice, " · /checkpoints compares, exports or restores it") ||
		strings.Contains(notice, " · incomplete") {
		return false
	}
	for i := len(t.entries) - 1; i >= 0; i-- {
		switch e := t.entries[i]; e.kind {
		case entryInfo, entryTip:
		case entryVerdict:
			if !strings.HasPrefix(e.text, "✓ verified") {
				return false
			}
			e.text += " · /undo takes it back"
			e.rendered = ""
			return true
		default:
			return false
		}
	}
	return false
}
