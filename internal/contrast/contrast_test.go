package contrast

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func changed(rel, before, after string) File {
	return File{Rel: rel, Before: []byte(before), After: []byte(after), Existed: before != "", Exists: after != ""}
}

const (
	goOld  = "package p\n\nfunc F() int { return 1 }\n"
	goNew  = "package p\n\nfunc F() int { return 2 }\n"
	oneT   = "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { F() }\n"
	twoT   = oneT + "\nfunc TestB(t *testing.T) { F() }\n"
	pyOld  = "def f():\n    return 1\n"
	pyNew  = "def f():\n    return 2\n"
	pyTest = "from m import f\n\n\nclass TestF:\n    def test_one(self):\n        assert f()\n"
)

func TestSelectNarrowsTheCommand(t *testing.T) {
	goSrc := changed("pkg/p.go", goOld, goNew)
	pySrc := changed("m.py", pyOld, pyNew)
	jsSrc := changed("src/m.ts", "export const a = 1\n", "export const a = 2\n")
	pkg := `{"scripts":{"test":"jest --coverage"}}`
	for name, tc := range map[string]struct {
		files   []File
		command string
		want    string // "" for nothing
	}{
		"go new test": {[]File{goSrc, changed("pkg/p_test.go", oneT, twoT)}, "go test ./...",
			"go test -v -count=1 -run '^(TestB)$' ./pkg"},
		"go in a subdirectory, with tags": {[]File{goSrc, changed("pkg/p_test.go", oneT, twoT)}, "cd pkg && go test -race -tags e2e ./...",
			"cd pkg && go test -tags e2e -v -count=1 -run '^(TestB)$' ./"},
		"go helper changed too": {[]File{goSrc, changed("pkg/p_test.go", oneT+"var n = 1\n", twoT+"var n = 2\n")}, "go test ./...",
			"go test -v -count=1 ./pkg"},
		"go renamed test":           {[]File{goSrc, changed("pkg/p_test.go", oneT, strings.ReplaceAll(oneT, "TestA", "TestZ"))}, "go test ./...", ""},
		"go comment in a test":      {[]File{goSrc, changed("pkg/p_test.go", oneT, "// x\n"+oneT)}, "go test ./...", ""},
		"go no source":              {[]File{changed("pkg/p_test.go", oneT, twoT)}, "go test ./...", ""},
		"go make":                   {[]File{goSrc, changed("pkg/p_test.go", oneT, twoT)}, "make test", ""},
		"go piped":                  {[]File{goSrc, changed("pkg/p_test.go", oneT, twoT)}, "go test ./... | tail", "go test -v -count=1 -run '^(TestB)$' ./pkg"},
		"other language's test too": {[]File{goSrc, changed("pkg/p_test.go", oneT, twoT), changed("test_m.py", "", pyTest)}, "go test ./...", ""},
		"pytest new file": {[]File{pySrc, changed("tests/test_m.py", "", pyTest)}, "pytest -x",
			"PYTHONDONTWRITEBYTECODE=1 pytest -p no:cacheprovider tests/test_m.py::TestF::test_one"},
		"pytest shared fixture changed": {[]File{pySrc, changed("test_m.py", "N = 1\n"+pyTest, "N = 2\n"+pyTest+"\n    def test_two(self):\n        pass\n")}, "python -m pytest",
			"PYTHONDONTWRITEBYTECODE=1 python -m pytest -p no:cacheprovider test_m.py"},
		"pytest changed data":  {[]File{pySrc, changed("tests/test_m.py", "", pyTest), changed("tests/golden.txt", "a", "b")}, "pytest", ""},
		"unittest":             {[]File{pySrc, changed("test_m.py", "", pyTest)}, "python -m unittest", ""},
		"jest through npm":     {[]File{jsSrc, changed("src/m.test.ts", "", "test('a', () => {})\n")}, "npm test", "CI=1 NO_COLOR=1 node_modules/.bin/jest --ci --no-cache --runTestsByPath src/m.test.ts"},
		"vitest":               {[]File{jsSrc, changed("src/m.test.ts", "", "x()\n")}, "npx vitest run", "CI=1 NO_COLOR=1 node_modules/.bin/vitest run src/m.test.ts"},
		"a changed snapshot":   {[]File{jsSrc, changed("src/m.test.ts", "", "x()\n"), changed("src/__tests__/__snapshots__/m.snap", "a", "b")}, "npx jest", ""},
		"mocha is not handled": {[]File{jsSrc, changed("src/m.test.ts", "", "x()\n")}, "npx mocha", ""},
	} {
		p, ok := Select(tc.files, []string{tc.command}, func(string) []byte { return []byte(pkg) })
		if got := p.Command; ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s: %q (%v), want %q", name, got, ok, tc.want)
		}
	}
}

func TestPreserving(t *testing.T) {
	for task, want := range map[string]bool{
		"refactor the parser":                         true,
		"rename Sum to Add":                           true,
		"add tests for the parser":                    true,
		"raise the test coverage of parse.go":         true,
		"optimise the loop":                           true,
		"fix the crash and add a test":                false,
		"rename the flag and fix its default":         false,
		"the total should be zero for negative input": false,
	} {
		if got := Preserving(task); got != want {
			t.Errorf("Preserving(%q) = %v", task, got)
		}
	}
}

func TestPassedNeedsTheTestsToHaveRun(t *testing.T) {
	for _, tc := range []struct {
		runner, out string
		want        bool
	}{
		{Go, "=== RUN   TestB\n--- PASS: TestB (0.00s)\nok p\n", true},
		{Go, "testing: warning: no tests to run\nPASS\n", false},
		{Go, "--- SKIP: TestB (0.00s)\nPASS\n", false},
		{"pytest", "2 passed in 0.01s", true},
		{"pytest", "1 passed, 1 skipped in 0.01s", false},
		{"pytest", "no tests ran", false},
		{"jest", "Tests:       3 passed, 3 total\n", true},
		{"jest", "Tests:       1 skipped, 3 passed, 4 total\n", false},
		{"vitest", "      Tests  3 passed (3)\n", true},
		{"node", "# pass 1\n# skipped 0\n", true},
		{"node", "# pass 0\n", false},
	} {
		p := Plan{runner: runner{name: tc.runner}, names: []string{"TestB"}}
		if got := p.passed(tc.out); got != tc.want {
			t.Errorf("%s %q = %v", tc.runner, tc.out, got)
		}
	}
}

// A copy that leads back to the work tree proves nothing.
func TestCheckRefusesACopyThatReachesTheWorkTree(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module p\nreplace x => "+root+"/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ran := 0
	run := func(context.Context, string) (bool, string) { ran++; return true, "--- PASS: TestB (0s)" }
	p := Plan{Lang: Go, Command: "go test", runner: runner{name: Go}, names: []string{"TestB"}}
	if Check(context.Background(), p, root, dir, run, func() error { return nil }) || ran != 0 {
		t.Fatalf("ran %d times", ran)
	}
}

// An install of the project, or a workspace link to it, would have the
// tests load the work tree whatever the copy holds.
func TestSharedSeesInstalledProjects(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	site := filepath.Join(t.TempDir(), "site-packages")
	mods := filepath.Join(root, "node_modules")
	for _, d := range []string{site, mods, filepath.Join(root, "packages", "lib")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	interp := func(path string) Run {
		return func(context.Context, string) (bool, string) { return true, "path=\npath=" + path + "\n" }
	}
	py := Plan{Lang: Python, runner: runner{name: "pytest", python: "python3"}}
	if shared(context.Background(), py, root, dir, interp(site)) {
		t.Error("an unrelated site-packages counts as shared")
	}
	if !shared(context.Background(), py, root, dir, interp(root+"/src")) {
		t.Error("a path into the tree is not seen")
	}
	if err := os.WriteFile(filepath.Join(site, "p.pth"), []byte(root+"/src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !shared(context.Background(), py, root, dir, interp(site)) {
		t.Error("an editable install is not seen")
	}
	js := Plan{Lang: JS}
	if shared(context.Background(), js, root, dir, nil) {
		t.Error("an empty node_modules counts as shared")
	}
	js.files = []File{changed("a.test.js", "", "require('../dist/a.js')")}
	if !shared(context.Background(), js, root, dir, nil) {
		t.Error("an import of built output is not seen")
	}
	js.files = nil
	if err := os.Symlink(filepath.Join(root, "packages", "lib"), filepath.Join(mods, "lib")); err != nil {
		t.Skip(err)
	}
	if !shared(context.Background(), js, root, dir, nil) {
		t.Error("a workspace link is not seen")
	}
}
