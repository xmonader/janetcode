package agent

import (
	"path"
	"sort"
	"strings"
)

// CompactPolicy overrides compaction for the models a glob names. Zero
// fields leave the default alone. There are no built-in policies.
type CompactPolicy struct {
	// Threshold is the compaction token count; it applies when the
	// session has no explicit compact_at.
	Threshold int
	// MinFloor replaces MinCompactAt's estimate of the fixed overhead.
	MinFloor int
	// LeanContext adds leanContextLine to the system prompt.
	LeanContext bool
}

// leanContextLine is the one line a lean_context policy adds. It asks for
// cheaper ways of looking, not for less work.
const leanContextLine = "Your context window is small. Prefer targeted reads (search first, then read_file with offset and limit) over whole-file reads, and do not repeat output you already have; carry on with the task as fully as before."

// CompactPolicyFor is the policy for a model id, whatever provider prefix
// the id carries, or the zero policy. When several globs match, the one
// with the most literal characters wins, then the alphabetically first.
func (a *Agent) CompactPolicyFor(model string) CompactPolicy {
	if len(a.CompactPolicies) == 0 {
		return CompactPolicy{}
	}
	id := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	var hit []string
	for g := range a.CompactPolicies {
		if ok, _ := path.Match(strings.ToLower(g), id); ok {
			hit = append(hit, g)
		}
	}
	if len(hit) == 0 {
		return CompactPolicy{}
	}
	lit := func(g string) int { return len(strings.NewReplacer("*", "", "?", "").Replace(g)) }
	sort.Slice(hit, func(i, j int) bool {
		if li, lj := lit(hit[i]), lit(hit[j]); li != lj {
			return li > lj
		}
		return hit[i] < hit[j]
	})
	return a.CompactPolicies[hit[0]]
}
