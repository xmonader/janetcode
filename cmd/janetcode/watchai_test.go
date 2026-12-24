package main

import (
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/headless"
)

// --watch-ai is the terminal session's: every other way of running says so.
func TestWatchAINeedsTheTerminalSession(t *testing.T) {
	for name, o := range map[string]*options{
		"-p":              {promptText: "x"},
		"--watch":         {watchCmd: "true"},
		"--web":           {web: true},
		"--acp":           {acpMode: true},
		"--mcp-serve":     {mcpServe: true},
		"--screen-reader": {screenReader: true},
	} {
		o.watchAI = true
		if err := checkModes(o, "", headless.FormatText); err == nil || !strings.Contains(err.Error(), "--watch-ai") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkModes(&options{watchAI: true}, "", headless.FormatText); err != nil {
		t.Errorf("the terminal session refused it: %v", err)
	}
}
