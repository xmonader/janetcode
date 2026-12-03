package tool

import "testing"

// One line is "1 line", not "1 lines"; the count still grows with the
// newlines the model has written.
func TestStreamingSummaryPluralisesLines(t *testing.T) {
	cases := []struct{ partial, want string }{
		{`{"path":"two.txt","content":"hello`, "two.txt · writing 1 line (16B) so far"},
		{`{"path":"two.txt","content":"a\nb\nc`, "two.txt · writing 3 lines (18B) so far"},
	}
	for _, c := range cases {
		if got := StreamingSummary("write_file", c.partial, nil); got != c.want {
			t.Errorf("%q: got %q, want %q", c.partial, got, c.want)
		}
	}
	if got := StreamingSummary("edit_file", `{"path":"x.go","new_string":"y`, nil); got != "x.go · editing 1 line (15B) so far" {
		t.Errorf("edit: got %q", got)
	}
}
