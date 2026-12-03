package session

import (
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The repository map rides in the user message as a separate block; the
// turn's prompt must be what was typed, whether the map is flagged
// Synthetic (current) or not (older logs).
func TestTurnsPromptExcludesRepositoryMap(t *testing.T) {
	const mapText = "[repository map: 26 source files]\nsrc/a.go: A"
	for name, mapBlock := range map[string]llm.Block{
		"synthetic": {Type: llm.BlockText, Text: mapText, Synthetic: true},
		"legacy":    {Type: llm.BlockText, Text: mapText},
	} {
		ev := []Event{{Type: TypeTurnStart, Turn: 1}, {Type: TypeUserMessage, Turn: 1, Message: &llm.Message{
			Role:   llm.RoleUser,
			Blocks: []llm.Block{{Type: llm.BlockText, Text: "continue"}, mapBlock},
		}}}
		got := Turns(ev)
		if len(got) != 1 || got[0].Text != "continue" {
			t.Errorf("%s: Turns = %+v, want prompt \"continue\"", name, got)
		}
	}
}
