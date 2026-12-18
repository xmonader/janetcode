package tool

import (
	"strings"
	"testing"
)

func TestReindentRung(t *testing.T) {
	py := "class A:\n    def f(self):\n        if x:\n            a()\n        return 1\n"
	cases := []struct {
		name, content, old, new, want string
		note, off                     bool
		errHas                        string
	}{
		{"tabs old, spaces file", py,
			"\t\tif x:\n\t\t\ta()\n", "\t\tif x:\n\t\t\ta()\n\t\t\tb()\n",
			"class A:\n    def f(self):\n        if x:\n            a()\n            b()\n        return 1\n", true, false, ""},
		{"spaces old, tab file", "func f() {\n\tif x {\n\t\ta()\n\t}\n}\n",
			"    if x {\n        a()\n    }\n", "    if x {\n        a()\n        b()\n    }\n",
			"func f() {\n\tif x {\n\t\ta()\n\t\tb()\n\t}\n}\n", true, false, ""},
		{"one level too shallow", py,
			"    if x:\n        a()\n", "    if x:\n        a()\n        c()\n",
			"class A:\n    def f(self):\n        if x:\n            a()\n            c()\n        return 1\n", true, false, ""},
		{"dedented old", py,
			"if x:\n    a()\n", "if x:\n    a()\nelse:\n    z()\n",
			"class A:\n    def f(self):\n        if x:\n            a()\n        else:\n            z()\n        return 1\n", true, false, ""},
		{"nested keeps relative", "a:\n  b:\n    c: 1\n    d:\n      e: 2\n",
			"b:\n  c: 1\n  d:\n    e: 2\n", "b:\n  c: 1\n  d:\n    e: 3\n    f: 4\n",
			"a:\n  b:\n    c: 1\n    d:\n      e: 3\n      f: 4\n", true, false, ""},
		{"single line inner whitespace", "x:\n    k:   v\n", "k: v", "k: w", "x:\n    k: w\n", true, false, ""},
		{"ambiguous", "if a:\n    x()\nif b:\n        x()\n", "\tx()\n", "y()\n", "", false, false, "lines 2, 4"},
		{"exact wins", "  a\n a\n", "  a\n", "b\n", "b\n a\n", false, false, ""},
		{"trailing ws rung wins", "  a  \n", "  a\n", "  b\n", "  b\n", false, false, ""},
		{"switch off", py, "    if x:\n        a()\n", "z\n", "", false, true, "not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, note, err := oneEdit{Old: c.old, New: c.new, noReindent: c.off}.apply(c.content, "f", 0, 1)
			if c.errHas != "" {
				if err == nil || !strings.Contains(err.Error(), c.errHas) {
					t.Fatalf("want error with %q, got %v", c.errHas, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
			if c.note != strings.Contains(note, "indentation adjusted") {
				t.Fatalf("note %q", note)
			}
		})
	}
}
