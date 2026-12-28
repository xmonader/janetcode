package textfmt

import "testing"

func TestLoose(t *testing.T) {
	text := Lower("anthropic/Claude-Sonnet-4 Anthropic")
	for word, want := range map[string]bool{
		"sonnet": true, "cldsnt": true, "sonet": true, "sonnte": true, "sonnot": true, "claued": true,
		"xyz": false, "snoo": false, "tn": false, "opus": false,
	} {
		cost, hits, ok := Loose(text, Lower(word))
		if ok != want {
			t.Errorf("Loose(%q) = %v", word, ok)
			continue
		}
		if ok && (len(hits) == 0 || (word == "sonnet") != (cost == 0)) {
			t.Errorf("Loose(%q) cost %d hits %v", word, cost, hits)
		}
	}
	// Positions count runes, so wide letters do not shift them.
	if _, hits, _ := Loose(Lower("模型-Big"), Lower("big")); len(hits) != 3 || hits[0] != 3 {
		t.Errorf("hits = %v", hits)
	}
	// The closer of two is cheaper.
	near, _, _ := Loose(Lower("cl-sonnet"), Lower("clsn"))
	far, _, _ := Loose(Lower("claude-sonnet"), Lower("clsn"))
	if near >= far {
		t.Errorf("near %d far %d", near, far)
	}
}
