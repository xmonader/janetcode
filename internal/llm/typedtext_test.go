package llm

import "testing"

func TestTypedTextSkipsHarnessBlocks(t *testing.T) {
	const mapText = "[repository map: 26 source files, ranked]\nsrc/a.go: A"
	cases := []struct {
		name string
		m    Message
		want string
	}{
		{"synthetic map", Message{Role: RoleUser, Blocks: []Block{
			{Type: BlockText, Text: "continue"},
			{Type: BlockText, Text: mapText, Synthetic: true},
		}}, "continue"},
		{"legacy unflagged map block", Message{Role: RoleUser, Blocks: []Block{
			{Type: BlockText, Text: "continue"},
			{Type: BlockText, Text: mapText},
		}}, "continue"},
		{"harness-only turn falls back to all text", Message{Role: RoleUser, Blocks: []Block{
			{Type: BlockText, Text: "[harness] nudge", Synthetic: true},
		}}, "[harness] nudge"},
		{"empty", Message{Role: RoleUser}, ""},
	}
	for _, c := range cases {
		if got := c.m.TypedText(); got != c.want {
			t.Errorf("%s: TypedText = %q, want %q", c.name, got, c.want)
		}
	}
}
