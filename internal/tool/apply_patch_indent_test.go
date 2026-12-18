package tool

import (
	"strings"
	"testing"
)

func hk(lines ...string) []patchHunk {
	var h patchHunk
	for _, l := range lines {
		h.lines = append(h.lines, patchLine{op: l[0], text: l[1:]})
	}
	return []patchHunk{h}
}

func TestPatchReindentSpacesToTabs(t *testing.T) {
	file := "func a() {\n\tx := 1\n\tif x > 0 {\n\t\treturn\n\t}\n}\n"
	got, notes, err := applyHunks(file, hk(" if x > 0 {", "+    y := 2", "     return", " }"), "f.go", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "\tif x > 0 {\n\t\ty := 2\n\t\treturn\n\t}") {
		t.Fatalf("got %q", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "indentation adjusted") {
		t.Fatalf("notes %v", notes)
	}
}

func TestPatchReindentPythonOffByOne(t *testing.T) {
	file := "class A:\n    def f(self):\n        a = 1\n        return a\n"
	got, _, err := applyHunks(file, hk("-    a = 1", "+    a = 2", "     return a"), "a.py", false)
	if err != nil {
		t.Fatal(err)
	}
	if got != "class A:\n    def f(self):\n        a = 2\n        return a\n" {
		t.Fatalf("got %q", got)
	}
}

func TestPatchReindentAmbiguous(t *testing.T) {
	file := "if a:\n    x = 1\nif b:\n        x = 1\n"
	_, _, err := applyHunks(file, hk("-x = 1", "+x = 2"), "a.py", false)
	if err == nil || !strings.Contains(err.Error(), "lines 2, 4") {
		t.Fatalf("err %v", err)
	}
}

func TestPatchReindentExactWins(t *testing.T) {
	file := "    x = 1\nx = 1\n"
	got, notes, err := applyHunks(file, hk("-x = 1", "+x = 2"), "a.py", false)
	if err != nil || got != "    x = 1\nx = 2\n" || len(notes) != 0 {
		t.Fatalf("%q %v %v", got, notes, err)
	}
}

func TestPatchReindentOff(t *testing.T) {
	_, _, err := applyHunks("    x = 1\n", hk("-x = 1", "+x = 2"), "a.py", true)
	if err == nil || !strings.Contains(err.Error(), "did not match") {
		t.Fatalf("err %v", err)
	}
}
