package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/llm"
)

// The sessions tool is deferred: with it on, the first request differs
// only by its name in tool_search's list. Without tool_search, or with
// JANETCODE_OFF=sessionrecall, there is no such tool.
func TestSessionsToolRegistration(t *testing.T) {
	build := func(off string, headless bool, exclude string) (string, bool) {
		t.Setenv("JANETCODE_OFF", off)
		d, sess := buildTestDeps(t)
		d.headless = headless
		filter, err := parseToolFilter("", exclude)
		if err != nil {
			t.Fatal(err)
		}
		d.tools = filter
		b, err := buildAgent(d, sess, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.close)
		_, registered := b.agent.Tools.Get("sessions")
		var defs []llm.ToolDef = b.agent.Tools.Defs()
		for _, def := range defs {
			if def.Name == "sessions" {
				t.Errorf("sessions is in the first request")
			}
		}
		raw, err := json.Marshal(defs)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw), registered
	}
	for _, headless := range []bool{false, true} {
		on, registered := build("", headless, "")
		if !registered {
			t.Fatalf("headless %v: not registered", headless)
		}
		off, registered := build("sessionrecall", headless, "")
		if registered {
			t.Errorf("headless %v: registered though switched off", headless)
		}
		t.Logf("headless %v: first request's tools grow by %d bytes", headless, len(on)-len(off))
		if headless && on != off {
			t.Errorf("a headless request changed")
		}
		if !headless && (len(on)-len(off) > len("sessions, ") || !strings.Contains(on, "sessions")) {
			t.Errorf("grew by %d bytes", len(on)-len(off))
		}
	}
	if _, registered := build("", false, "tool_search"); registered {
		t.Error("registered without tool_search")
	}
}
