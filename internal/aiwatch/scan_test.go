package aiwatch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// found renders markers as "line:mark" for comparison.
func found(name, src string) string {
	var out []string
	for _, m := range markers(syntaxFor(name), src) {
		mark := string(m.mark)
		if m.mark == 0 {
			mark = "ctx"
		}
		out = append(out, fmt.Sprintf("%d:%s", m.line, mark))
	}
	return strings.Join(out, " ")
}

func TestMarkers(t *testing.T) {
	for _, tc := range []struct{ file, src, want string }{
		{"a.go", "// make this retry AI!", "1:!"},
		{"a.go", "x := 1 // why global? AI?", "1:?"},
		{"a.go", "// AI! add a test", "1:!"},
		{"a.go", "// ai, handle nil", "1:ctx"},
		{"a.go", "// the cache lives here AI", "1:ctx"},
		{"a.py", "# why is this global? AI?", "1:?"},
		{"a.sql", "-- index this AI!", "1:!"},
		{"a.lisp", ";; fix the recursion ai!", "1:!"},
		{"a.css", "/* darker AI! */", "1:!"},
		{"a.html", "<p></p> <!-- add alt text AI! -->", "1:!"},
		{"a.go", "/*\n * rename it AI!\n */", "2:!"},
		{"Makefile", "all: # parallelise AI!", "1:!"},
		// The marker is a word of its own.
		{"a.go", "// say Thai!", ""},
		{"a.go", "// see xAI!", ""},
		{"a.go", "// openAI?", ""},
		{"a.go", "// AI!important is not one", ""},
		{"a.go", "// the AI! in the middle of a sentence", ""},
		{"a.go", "// AI-generated", ""},
		// Strings are not comments.
		{"a.go", `s := "// do it AI!"`, ""},
		{"a.go", "s := `\n// do it AI!\n`", ""},
		{"a.go", `r := '"'; s := "x" // real AI!`, "1:!"},
		{"a.js", "const s = `\n# x\n// do it AI!\n`;", ""},
		{"a.js", `const s = '// do it AI!';`, ""},
		{"a.py", "s = \"\"\"\n# do it AI!\n\"\"\"\n# real AI!", "4:!"},
		{"a.py", "s = '# AI!'", ""},
		{"a.sh", "echo 'a\n# do it AI!\n'", ""},
		{"a.sh", "echo ${x#AI!}", ""},
		{"a.yaml", "note: don't stop # real AI!", "1:!"},
		{"a.yaml", `note: "# AI!"`, ""},
		{"a.rs", "fn f<'a>(x: &'a str) {} // real AI!", "1:!"},
		// Code is not a comment.
		{"a.py", "x = AI!", ""},
	} {
		if got := found(tc.file, tc.src); got != tc.want {
			t.Errorf("%s %q: got %q, want %q", tc.file, tc.src, got, tc.want)
		}
	}
	for _, name := range []string{"README.md", "notes.txt", "data.json", "noext"} {
		if syntaxFor(name) != nil {
			t.Errorf("%s is read for comments", name)
		}
	}
}

func TestMarkerQuotesItsBlock(t *testing.T) {
	m := markers(syntaxFor("a.go"), "package a\n\n// Bound the retries,\n// and log each one. AI!\nfunc f() {}\n// unrelated")
	if len(m) != 1 || !slices.Equal(m[0].text, []string{"// Bound the retries,", "// and log each one. AI!"}) {
		t.Fatalf("got %+v", m)
	}
}
