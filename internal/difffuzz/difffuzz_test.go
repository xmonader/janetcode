package difffuzz

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBehaviourPreserving(t *testing.T) {
	yes := []string{
		"Refactor the parser into smaller functions.",
		"Clean up util.go; behaviour must not change.",
		"Optimise Sum for large inputs.",
		"Fix the naming in parse.go without changing its behaviour.",
		"Speed up the tokenizer. Behavior should stay the same.",
		"This is a behaviour-preserving rewrite of the cache.",
	}
	no := []string{
		"Fix the off-by-one bug in Parse.",
		"Refactor the parser and add support for quoted fields.",
		"Implement the --json flag.",
		"Why is this slow?",
		"",
	}
	for _, s := range yes {
		if !BehaviourPreserving(s) {
			t.Errorf("BehaviourPreserving(%q) = false", s)
		}
	}
	for _, s := range no {
		if BehaviourPreserving(s) {
			t.Errorf("BehaviourPreserving(%q) = true", s)
		}
	}
}

const oldSrc = `package calc

import "strings"

// Split splits on commas, keeping empty fields.
func Split(s string) []string { return strings.Split(s, ",") }

func clamp(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

// Clamp is the public face of clamp.
func Clamp(n int) int { return clamp(n) }

// Same did not change.
func Same(s string) int { return len(s) }

// Chan returns a channel, which does not compare by value.
func Chan(n int) chan int { return make(chan int, n) }

type T struct{}

func (T) M(n int) int { return n }
`

func TestAnalysePicksChangedAndAffected(t *testing.T) {
	newSrc := strings.Replace(oldSrc, "if n < 0 {", "if n <= 0 {", 1)
	newSrc = strings.Replace(newSrc, "return make(chan int, n)", "m := n; return make(chan int, m)", 1)
	an, err := analyse(map[string][]byte{"c.go": []byte(oldSrc)}, map[string][]byte{"c.go": []byte(newSrc)})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tg := range an.choose(func(goTarget) bool { return true }) {
		names = append(names, tg.name+":"+tg.why)
	}
	if got := strings.Join(names, ","); got != "Clamp:it calls clamp, which changed" {
		t.Errorf("targets = %s", got)
	}
	if an.skipped["with results that do not compare by value"] != 1 {
		t.Errorf("skipped = %v, want Chan left out for its result", an.skipped)
	}
}

func TestAnalyseSkipsChangedSignature(t *testing.T) {
	newSrc := strings.Replace(oldSrc, "func Split(s string) []string { return strings.Split(s, \",\") }", "func Split(s string, sep string) []string { return strings.Split(s, sep) }", 1)
	an, err := analyse(map[string][]byte{"c.go": []byte(oldSrc)}, map[string][]byte{"c.go": []byte(newSrc)})
	if err != nil {
		t.Fatal(err)
	}
	if len(an.public)+len(an.private) != 0 || an.skipped["with a changed signature"] != 1 {
		t.Errorf("targets %v skipped %v", an.public, an.skipped)
	}
}

func TestSeedTuplesFitTheirTypes(t *testing.T) {
	pool := literalSeeds(map[string][]byte{"x_test.go": []byte(`package x
var _ = []any{"a,b", 300, -1, 'z', 2.5}`)})
	got := strings.Join(seedTuples([]string{"string", "uint8", "float64", "bool", "[]byte"}, pool), "\n")
	if strings.Contains(got, "uint8(300)") || strings.Contains(got, "uint8(-1)") {
		t.Errorf("an integer that does not fit its type was seeded:\n%s", got)
	}
	for _, want := range []string{`"", uint8(0), float64(0), false, []byte(nil)`, `"a,b"`, "uint8(122)", "float64(2.5)"} {
		if !strings.Contains(got, want) {
			t.Errorf("seeds missing %s:\n%s", want, got)
		}
	}
}

func TestParseDivergence(t *testing.T) {
	out := "--- FAIL: FuzzDiff_Split (0.01s)\n    difffuzz_test.go:40: " + divergeMark + `{"func":"Split","input":"Split(\"a,\")","new":"[]string{\"a\"}","old":"[]string{\"a\", \"\"}"}` + "\nFAIL\n"
	d := parseDivergence(out)
	if d == nil || d.Func != "Split" || d.Input != `Split("a,")` || d.Old != `[]string{"a", ""}` {
		t.Fatalf("parseDivergence = %+v", d)
	}
	if parseDivergence("ok  	x	0.1s\n") != nil {
		t.Error("divergence found in a passing run")
	}
}

func TestRunSkipsWithoutGo(t *testing.T) {
	r := Run(context.Background(), Request{Files: []File{{Rel: "README.md"}}})
	if r.Skipped == "" || r.Diverged != nil {
		t.Errorf("report = %+v", r)
	}
}

// goModule writes a one-package module holding newSrc, and returns the
// File for its change from oldSrc.
func goModule(t *testing.T, before, after string) (string, []File) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o644))
	must(os.MkdirAll(filepath.Join(root, "internal", "calc"), 0o755))
	must(os.WriteFile(filepath.Join(root, "internal", "calc", "calc.go"), []byte(after), 0o644))
	must(os.WriteFile(filepath.Join(root, "internal", "calc", "calc_test.go"), []byte("package calc\n\nimport \"testing\"\n\nfunc TestSplit(t *testing.T) { _ = Split(\"x,y\") }\n"), 0o644))
	return root, []File{{Rel: "internal/calc/calc.go", Before: []byte(before), After: []byte(after), Existed: true, Exists: true}}
}

func TestRunFindsSubtleChange(t *testing.T) {
	needSandbox(t)
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	// The refactor drops empty fields: the test's "x,y" cannot tell.
	after := strings.Replace(oldSrc, `func Split(s string) []string { return strings.Split(s, ",") }`,
		`func Split(s string) []string { return strings.FieldsFunc(s, func(r rune) bool { return r == ',' }) }`, 1)
	root, files := goModule(t, oldSrc, after)
	r := Run(context.Background(), Request{Root: root, Files: files, Budget: 10 * time.Second})
	if r.Diverged == nil || r.Diverged.Func != "Split" {
		t.Fatalf("no divergence: %+v\n%s", r, r.Output)
	}
	if !strings.Contains(r.Summary(), "Split behaves differently") {
		t.Errorf("summary: %s", r.Summary())
	}
	// Nothing was written to the workspace.
	if _, err := os.Stat(filepath.Join(root, "internal", "calc", goOldDir)); err == nil {
		t.Error("the old package was written into the workspace")
	}
}

func TestRunPassesARealRefactor(t *testing.T) {
	needSandbox(t)
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	after := strings.Replace(oldSrc, "if n < 0 {\n\t\treturn 0\n\t}\n\treturn n", "return max(n, 0)", 1)
	root, files := goModule(t, oldSrc, after)
	r := Run(context.Background(), Request{Root: root, Files: files, Budget: 3 * time.Second})
	if r.Diverged != nil || r.Skipped != "" {
		t.Fatalf("report = %+v\n%s", r, r.Output)
	}
	if len(r.Targets) != 1 || r.Targets[0].Func != "Clamp" || !r.Targets[0].Passed {
		t.Errorf("targets = %+v", r.Targets)
	}
}

// Code under comparison that leaves a child running (a server started
// and never stopped) must not outlive the run: cancelling it has to kill
// the test binary and what it started, not go test alone.
func TestRunKillsALeakedChildOnCancel(t *testing.T) {
	needSandbox(t)
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep")
	}
	const marker = "137.25" // an odd sleep, so pgrep finds only this test's
	leak := strings.Replace(oldSrc, `import "strings"`, `import (
	"os"
	"os/exec"
	"strings"
)

func init() {
	c := exec.Command("sleep", "`+marker+`")
	c.Stdout = os.Stdout
	_ = c.Start()
}`, 1)
	after := strings.Replace(leak, "if n < 0 {\n\t\treturn 0\n\t}\n\treturn n", "return max(n, 0)", 1)
	root, files := goModule(t, leak, after)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	Run(ctx, Request{Root: root, Files: files, Budget: 2 * time.Second})
	time.Sleep(500 * time.Millisecond)
	if out, err := exec.Command("pgrep", "-f", "sleep "+marker).Output(); err == nil {
		_ = exec.Command("pkill", "-f", "sleep "+marker).Run()
		t.Fatalf("the child outlived the cancelled run: pids %s", strings.TrimSpace(string(out)))
	}
}

// Each function holds a seeded change its inputs reach, in a shape a
// harness outside the package could not call: the report names it.
func TestRunReachesInsideThePackage(t *testing.T) {
	needSandbox(t)
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	const decls = "\n\ntype Opts struct {\n\tWidth int\n\tName string\n\tlog func(string)\n}\n\ntype Mode string\n\ntype node struct {\n\tval string\n\tnext *node\n}\n\nvar _ = strings.ToUpper\n\n"
	for _, c := range []struct{ name, pkg, before, after, fn string }{
		{"unexported", "p", `func low(s string) string { return strings.TrimSpace(s) }`, `func low(s string) string { return strings.Trim(s, " ") }`, "low"},
		{"value method", "p", `func (o Opts) Wide() bool { return o.Width > 80 }`, `func (o Opts) Wide() bool { return o.Width >= 80 }`, "Opts.Wide"},
		{"pointer method", "p", `func (o *Opts) Label(n int) string { if n > o.Width { return o.Name }; return "" }`, `func (o *Opts) Label(n int) string { if n >= o.Width { return o.Name }; return "" }`, "Opts.Label"},
		{"struct parameter", "p", `func Fit(o Opts, s string) string { if o.Width < 0 { return "" }; return s }`, `func Fit(o Opts, s string) string { if o.Width <= 0 { return "" }; return s }`, "Fit"},
		{"named string", "p", `func (m Mode) Known() bool { return m == "x" || m == "" }`, `func (m Mode) Known() bool { return m == "x" }`, "Mode.Known"},
		{"list and variadic", "p", `func Join(sep string, xs ...string) string { return strings.Join(xs, sep) }`, `func Join(sep string, xs ...string) string { return strings.TrimSpace(strings.Join(xs, sep)) }`, "Join"},
		{"pointer result", "p", `func Parse(s string) *node { return &node{val: s, next: &node{val: "x"}} }`, `func Parse(s string) *node { return &node{val: s, next: &node{val: "y"}} }`, "Parse"},
		{"main package", "main", `func low(s string) string { return strings.TrimSpace(s) }`, `func low(s string) string { return strings.Trim(s, " ") }`, "low"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := func(fn string) string {
				s := "package " + c.pkg + "\n\nimport \"strings\"" + decls + fn + "\n"
				if c.pkg == "main" {
					s += "\nfunc main() {}\n"
				}
				return s
			}
			root := t.TempDir()
			for name, data := range map[string]string{"go.mod": "module example.com/p\n\ngo 1.22\n", "p.go": src(c.after), "p_test.go": "package " + c.pkg + "\n\nvar _ = []any{\" a\\t\", 80}\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := Run(context.Background(), Request{Root: root, Budget: 5 * time.Second,
				Files: []File{{Rel: "p.go", Before: []byte(src(c.before)), After: []byte(src(c.after)), Existed: true, Exists: true}}})
			if r.Diverged == nil || r.Diverged.Func != c.fn {
				t.Fatalf("no divergence in %s: %+v\n%s", c.fn, r, r.Output)
			}
			t.Log(r.Summary())
			// The same code on both sides must agree, addresses and all.
			if c.name == "pointer result" {
				same := strings.Replace(src(c.before), "return &node{val: s, next", "n := s; return &node{val: n, next", 1)
				if err := os.WriteFile(filepath.Join(root, "p.go"), []byte(same), 0o644); err != nil {
					t.Fatal(err)
				}
				r := Run(context.Background(), Request{Root: root, Budget: 2 * time.Second,
					Files: []File{{Rel: "p.go", Before: []byte(src(c.before)), After: []byte(same), Existed: true, Exists: true}}})
				if r.Diverged != nil || r.Skipped != "" || len(r.Targets) != 1 || !r.Targets[0].Passed {
					t.Errorf("a refactor returning a pointer: %+v\n%s", r, r.Output)
				}
			}
		})
	}
}

// A generator kept beside a library, package main behind an ignore tag, is
// no part of the package.
func TestRunIgnoresFilesTheBuildExcludes(t *testing.T) {
	needSandbox(t)
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	after := strings.Replace(oldSrc, "if n < 0 {", "if n <= 1 {", 1)
	root, files := goModule(t, oldSrc, after)
	if err := os.WriteFile(filepath.Join(root, filepath.Dir(files[0].Rel), "a_gen.go"), []byte("//go:build ignore\n\npackage main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := Run(context.Background(), Request{Root: root, Files: files, Budget: 3 * time.Second})
	if r.Diverged == nil {
		t.Fatalf("no divergence: %+v", r)
	}
}
