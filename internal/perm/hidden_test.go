package perm

import "testing"

func decide(t *testing.T, f File, cmd string) Verdict {
	t.Helper()
	rs, err := f.Rules()
	if err != nil {
		t.Fatal(err)
	}
	v, _, _ := rs.DecideCall(bashCall("/work/repo", cmd))
	return v
}

// An allow rule for one command covered whatever stood on the lines after
// a comment with an apostrophe, a deny rule for that command included.
func TestRulesSeeTheCommandsAfterAComment(t *testing.T) {
	allow := []string{"bash(go test *)"}
	cmd := "go test ./... # don't cache\nrm -rf src"
	for _, deny := range [][]string{{"bash(rm *)"}, {"bash(cmd:rm *)"}} {
		if v := decide(t, File{Allow: allow, Deny: deny}, cmd); v != Denied {
			t.Errorf("deny %v: verdict %v, want denied", deny, v)
		}
	}
	if v := decide(t, File{Allow: allow}, cmd); v != Ask {
		t.Errorf("verdict %v, want ask", v)
	}
	if v := decide(t, File{Allow: allow}, "go test ./... # don't cache"); v != Allowed {
		t.Errorf("a trailing comment: verdict %v, want allowed", v)
	}
}

// A line that cannot be read to its end may run something nobody saw: a
// wildcard does not cover it, a rule for every command does.
func TestAWildcardDoesNotCoverAnUnreadableLine(t *testing.T) {
	cmd := "go test ./... 'x"
	if v := decide(t, File{Allow: []string{"bash(go test *)"}}, cmd); v != Ask {
		t.Errorf("verdict %v, want ask", v)
	}
	for _, r := range []string{"bash", "bash(*)", "bash(" + cmd + ")"} {
		if v := decide(t, File{Allow: []string{r}}, cmd); v != Allowed {
			t.Errorf("%s: verdict %v, want allowed", r, v)
		}
	}
}
