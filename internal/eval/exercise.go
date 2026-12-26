package eval

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/tool"
)

// A pass-rate delta says nothing about a feature that never ran. A
// comparison therefore counts, from the event log every run keeps, how
// often the feature under test did something in each arm.

// Toggles are what an arm ran with that another arm may not have.
type Toggles struct {
	Off []string `json:"off,omitempty"` // --eval-off names
	On  []string `json:"on,omitempty"`  // optional features its config set
}

// featureAlias maps a --eval-off name to the config key of the feature.
var featureAlias = map[string]string{
	"testcontrast": "test_contrast",
	"testledger":   "test_ledger",
	"probes":       "probe_ledger",
	"probememory":  "probe_memory",
	"readblame":    "read_blame",
	"numclaim":     "numeric_claims",
}

// trace is how one feature shows in a run's log. Only features that write
// an event when they act are listed: the others are unknown, not zero.
type trace struct {
	did  string
	seen func(session.Event) bool
}

func notice(name string, acted func(session.Event) bool) func(session.Event) bool {
	return func(e session.Event) bool {
		return e.Type == session.TypeNotice && e.Name == name && (acted == nil || acted(e))
	}
}

func flagged(e session.Event) bool { return e.IsError }

func typed(t string) func(session.Event) bool {
	return func(e session.Event) bool { return e.Type == t }
}

var traces = map[string]trace{
	"test_contrast": {"found tests that pass on the old code", notice("testcontrast", flagged)},
	"test_ledger":   {"flagged the tests", func(e session.Event) bool { return e.Type == session.TypeTestLedger && e.IsError }},
	"localize_failures": {"localized a failure", notice("localize", func(e session.Event) bool {
		return !strings.HasPrefix(e.Output, "localize skipped")
	})},
	"diff_fuzz": {"fuzzed a change", notice("difffuzz", func(e session.Event) bool {
		return !strings.HasPrefix(e.Output, "differential fuzz skipped")
	})},
	"probe_ledger": {"ran the model's probes", notice("probes/ledger", nil)},
	"probe_memory": {"armed a remembered probe", notice("probes/memory", func(e session.Event) bool {
		return !strings.HasPrefix(e.Output, "0 ")
	})},
	"numeric_claims": {"found an unbacked number", notice("numclaim", flagged)},
	"subagent_merge": {"merged a subagent's work", notice("subagent/merge", nil)},
	"verify":         {"ran a check", typed(session.TypeGate)},
	"decisions":      {"recorded a decision", typed(session.TypeDecision)},
	"conflict_exit":  {"ended on a conflict", typed(session.TypeConflict)},
	"toolnudge": {"hinted at a tool", func(e session.Event) bool {
		return e.Type == session.TypeToolResult && strings.Contains(e.Output, tool.NudgeMarker)
	}},
}

// UnderTest names the features the two arms differ in: those switched off
// or set on in one and not the other. Files written before arms recorded
// that are read by their variant label.
func UnderTest(base, cur File) []string {
	sets := func(f File, other File) map[string]bool {
		m := map[string]bool{}
		add := func(prefix, name string) {
			if a := featureAlias[name]; a != "" {
				name = a
			}
			m[prefix+name] = true
		}
		if f.Toggles != nil && other.Toggles != nil {
			for _, n := range f.Toggles.Off {
				add("off ", n)
			}
			for _, n := range f.Toggles.On {
				add("on ", n)
			}
			return m
		}
		off := false
		for _, part := range strings.Split(f.Variant, ",") {
			part = strings.TrimSpace(part)
			if rest, ok := strings.CutPrefix(part, "off:"); ok {
				off, part = true, rest
			} else if strings.HasPrefix(part, "route:") {
				off, part = false, "route_cheap"
			}
			switch {
			case off:
				add("off ", part)
			case part == "route_cheap" || traces[part].seen != nil || featureAlias[part] != "":
				add("on ", part)
			}
		}
		return m
	}
	b, c := sets(base, cur), sets(cur, base)
	var out []string
	for _, pair := range [][2]map[string]bool{{b, c}, {c, b}} {
		for k := range pair[0] {
			if !pair[1][k] {
				_, name, _ := strings.Cut(k, " ")
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// ArmExercise is how often a feature did something in one arm: runs and
// tasks among those that kept a log.
type ArmExercise struct {
	Fired, Runs, FiredTasks, Tasks int
}

// Exercise is one feature's count in both arms. Known is false when it
// leaves no trace to count, or neither arm kept one.
type Exercise struct {
	Feature, Did  string
	Known         bool
	Base, Current ArmExercise
}

// Exercised counts each feature under test in the two arms.
func Exercised(base, cur File) []Exercise {
	var out []Exercise
	for _, name := range UnderTest(base, cur) {
		t, ok := traces[name]
		x := Exercise{Feature: name, Did: t.did}
		if ok {
			x.Base, x.Current = countArm(t, base.Results), countArm(t, cur.Results)
			x.Known = x.Base.Runs > 0 && x.Current.Runs > 0
		}
		out = append(out, x)
	}
	return out
}

func countArm(t trace, results []Result) ArmExercise {
	var a ArmExercise
	tasks := map[string]bool{}
	for _, r := range results {
		if !r.Scored() || len(r.Events) == 0 {
			continue
		}
		fired := slices.ContainsFunc(r.Events, t.seen)
		a.Runs++
		if fired {
			a.Fired++
		}
		tasks[r.Name] = tasks[r.Name] || fired
	}
	for _, fired := range tasks {
		a.Tasks++
		if fired {
			a.FiredTasks++
		}
	}
	return a
}

// rarely is the share of runs under which a delta is not about the feature.
const rarely = 0.10

// notExercised is what goes beside the pass-rate delta for the features
// that hardly ran in either arm.
func notExercised(xs []Exercise) string {
	var out strings.Builder
	for _, x := range xs {
		if !x.Known {
			continue
		}
		most := x.Current
		if x.Base.Fired*x.Current.Runs > x.Current.Fired*x.Base.Runs {
			most = x.Base
		}
		if float64(most.Fired) >= rarely*float64(most.Runs) {
			continue
		}
		name := ""
		if len(xs) > 1 {
			name = x.Feature + " "
		}
		fmt.Fprintf(&out, " · %snot exercised: fired in %d of %d runs", name, most.Fired, most.Runs)
	}
	return out.String()
}

func writeExercise(w io.Writer, xs []Exercise) {
	for _, x := range xs {
		if !x.Known {
			fmt.Fprintf(w, "%s fired: unknown (no countable trace in the run logs)\n", x.Feature)
			continue
		}
		arm := func(a ArmExercise) string {
			return fmt.Sprintf("%d of %d runs, %d of %d tasks", a.Fired, a.Runs, a.FiredTasks, a.Tasks)
		}
		fmt.Fprintf(w, "%s fired (%s): base %s · current %s\n", x.Feature, x.Did, arm(x.Base), arm(x.Current))
	}
}
