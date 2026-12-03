package session

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/llm"
)

// The resume picker searches what was said, not what tools printed: a
// conversation that merely read a file mentioning a word is not one
// about it.
func TestConversationTextKeepsOnlyWhatWasSaid(t *testing.T) {
	msgs := []llm.Message{
		llm.TextMessage(llm.RoleUser, "fix the tokenizer"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{
			{Type: llm.BlockThinking, Text: "secret reasoning"},
			{Type: llm.BlockText, Text: "Looking at the lexer."},
			{Type: llm.BlockToolUse, Name: "read_file", ID: "t1"},
		}},
		{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "t1", Text: "file body mentions zebra"}}},
		llm.HarnessMessage(llm.RoleUser, "a background job finished: giraffe"),
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "[repository map: 12 files] walrus"},
			{Type: llm.BlockText, Text: "and the parser too"},
		}},
	}
	got := ConversationText(msgs, 1<<20)
	if got != "fix the tokenizer\nLooking at the lexer.\nand the parser too" {
		t.Fatalf("text = %q", got)
	}
	for _, leaked := range []string{"zebra", "giraffe", "walrus", "secret"} {
		if strings.Contains(got, leaked) {
			t.Errorf("%q leaked into the searchable text", leaked)
		}
	}
	if ConversationText(nil, 100) != "" {
		t.Error("no messages should give no text")
	}
}

// The cap bounds memory per session, and never splits a rune.
func TestConversationTextIsCappedOnARuneBoundary(t *testing.T) {
	msgs := []llm.Message{
		llm.TextMessage(llm.RoleUser, "ab"),
		llm.TextMessage(llm.RoleAssistant, "ééééé"),
		llm.TextMessage(llm.RoleUser, "never reached"),
	}
	got := ConversationText(msgs, 6) // "ab\n" + 3 bytes: one é and half another
	if got != "ab\né" || !utf8.ValidString(got) {
		t.Fatalf("capped text = %q", got)
	}
	if got := ConversationText(msgs, 2); got != "ab" {
		t.Fatalf("cap at the first message = %q", got)
	}
}

func TestConversationTextsSkipsWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "/p", "fake", "m")
	if err != nil {
		t.Fatal(err)
	}
	m := llm.TextMessage(llm.RoleUser, "about the cache")
	if _, err := s.Append(Event{Type: TypeUserMessage, Surface: true, Message: &m}); err != nil {
		t.Fatal(err)
	}
	got := ConversationTexts(dir, []string{s.Meta.ID, "20000101-000000-gone", "../escape"}, 1024)
	if len(got) != 1 || got[s.Meta.ID] != "about the cache" {
		t.Fatalf("texts = %q", got)
	}
}

// A match on the extra key keeps the ancestors, the same as a match on
// the title would.
func TestFilterLineageByMatchesTheGivenKey(t *testing.T) {
	nodes := Lineage([]Info{
		info("a", "", "parser work"),
		info("b", "a", "a fork"),
		info("c", "", "other"),
	}, "")
	said := map[string]string{"b": "we talked about zebras", "c": "nothing much"}
	has := func(n Node, w string) bool {
		return strings.Contains(strings.ToLower(n.SearchKey()), w) || strings.Contains(said[n.Info.Meta.ID], w)
	}
	if got := shape(FilterLineageBy(nodes, "ZEBRAS fork", has)); got != "a (context)\n└ b\n" {
		t.Fatalf("filtered:\n%s", got)
	}
	if out := FilterLineage(nodes, "zebras"); len(out) != 0 {
		t.Fatalf("the plain filter matched text it does not search: %s", shape(out))
	}
}

func TestSnippetFindsTheWord(t *testing.T) {
	text := "first line\nthe Zebra crossed here\nlast"
	if got := Snippet(text, "zebra"); got != "the Zebra crossed here" {
		t.Fatalf("snippet = %q", got)
	}
	if Snippet(text, "lion") != "" || Snippet(text, "") != "" {
		t.Fatal("a word that is not there should give no snippet")
	}
}
