package tool

import (
	"encoding/json"
	"testing"
)

func TestTakeIntent(t *testing.T) {
	// Stripping leaves input the tools can still decode with unknown
	// fields disallowed.
	got, rest := TakeIntent(json.RawMessage(`{"intent":"read the config","path":"a.go"}`))
	if got != "read the config" {
		t.Fatalf("intent = %q", got)
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(rest, &in); err != nil {
		t.Fatalf("the remaining input must decode strictly: %v", err)
	}
	if in.Path != "a.go" {
		t.Fatalf("path = %q", in.Path)
	}

	// Absent, empty and malformed inputs are all left alone.
	if got, rest := TakeIntent(json.RawMessage(`{"path":"a"}`)); got != "" || string(rest) != `{"path":"a"}` {
		t.Fatalf("untouched input changed: %q %s", got, rest)
	}
	if _, rest := TakeIntent(nil); rest != nil {
		t.Fatal("nil input should stay nil")
	}
	if _, rest := TakeIntent(json.RawMessage(`not json`)); string(rest) != "not json" {
		t.Fatal("unparseable input should pass through")
	}
}
