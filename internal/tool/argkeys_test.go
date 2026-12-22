package tool

import (
	"encoding/json"
	"testing"
)

func TestFoldKeys(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"path":{},"content":{},"id":{},"ID":{}}}`)
	for _, c := range []struct{ in, want string }{
		{`{"path":"a","content":"b"}`, `{"path":"a","content":"b"}`},
		{`{"PATH":"a", "Content":{"Path":1,"path":2}}`, `{"path":"a","content":{"Path":1,"path":2}}`},
		{`{"id":1,"ID":2}`, `{"id":1,"ID":2}`}, // both declared, as an MCP server may
		{`{"Other":1}`, `{"Other":1}`},
		{`{}`, `{}`},
		{``, ``},
		{`[1]`, `[1]`},
		{`{"path":`, `{"path":`},
	} {
		got, err := FoldKeys(json.RawMessage(c.in), schema)
		if err != nil || string(got) != c.want {
			t.Errorf("FoldKeys(%s) = %s, %v; want %s", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{
		`{"path":"a","Path":"b"}`, `{"path":"a","path":"b"}`, `{"Path":"a","PATH":"b"}`,
		`{"other":1,"Other":2}`, `{"path":"a","\u0050ath":"b"}`,
	} {
		if got, err := FoldKeys(json.RawMessage(in), schema); err == nil {
			t.Errorf("FoldKeys(%s) = %s, want an error", in, got)
		}
	}
	// json also folds the long s to s.
	if got, err := FoldKeys(json.RawMessage(`{"ſtdin":"x"}`), json.RawMessage(`{"properties":{"stdin":{}}}`)); err != nil || string(got) != `{"stdin":"x"}` {
		t.Errorf("long s: %s, %v", got, err)
	}
}

func TestFoldKeysInsideArguments(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"edits":{"type":"array","items":{"type":"object","properties":{"old":{},"new":{}}}},"any":{"type":"object"},"loose":true}}`)
	for in, want := range map[string]string{
		`{"edits":[{"old":"a","New":"b"}]}`:           `{"edits":[{"old":"a","new":"b"}]}`,
		`{"edits":"[{\"old\":\"a\",\"New\":\"b\"}]"}`: `{"edits":[{"old":"a","new":"b"}]}`,
		`{"edits":[{"old":"a","new":"b"}]}`:           `{"edits":[{"old":"a","new":"b"}]}`,
		`{"any":{"k":1,"K":2},"loose":{"a":1,"A":2}}`: `{"any":{"k":1,"K":2},"loose":{"a":1,"A":2}}`,
		`{"edits":"not a list"}`:                      `{"edits":"not a list"}`,
		`{"edits":null}`:                              `{"edits":null}`,
	} {
		if got, err := FoldKeys(json.RawMessage(in), schema); err != nil || string(got) != want {
			t.Errorf("FoldKeys(%s) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{
		`{"edits":[{"old":"a","new":"shown","New":"hidden"}]}`,
		`{"edits":"[{\"new\":\"shown\",\"New\":\"hidden\"}]"}`,
	} {
		if got, err := FoldKeys(json.RawMessage(in), schema); err == nil {
			t.Errorf("FoldKeys(%s) = %s, want an error", in, got)
		}
	}
}
