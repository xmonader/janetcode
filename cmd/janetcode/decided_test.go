package main

import "testing"

// What a session has on without being asked: there is no setting for any
// of it.
func TestSessionHasTheDecidedBehaviourOn(t *testing.T) {
	d, sess := buildTestDeps(t)
	b := newAgentBuilder(d, sess, nil)
	for _, step := range []func() error{b.stepSandbox, b.stepWorkspace, b.stepLoops, b.stepCore} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	for name, on := range map[string]bool{
		"verify_baseline": b.ag.VerifyBaseline,
		"keep_awake":      b.ag.KeepAwake,
		"conflict_exit":   b.ag.ConflictExit,
		"proof_notes":     b.ag.ProofNotes,
		"read_blame":      b.ag.ReadBlame,
		"cold_prune":      b.ag.ColdPrune,
		"test_contrast":   b.ag.TestContrast,
		"probe_ledger":    b.ag.ProbeLedger,
		"plan_file":       b.ag.PlanFile,
		"localize":        b.ag.LocalizeFailures && b.ag.Localize != nil,
		"cache_warming":   b.ag.CacheWarm > 0,
	} {
		if !on {
			t.Errorf("%s is off", name)
		}
	}
}
