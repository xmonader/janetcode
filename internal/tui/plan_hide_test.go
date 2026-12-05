package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/session"
)

// show_plan=false hides the sticky plan strip under the header, gives its
// rows back to the transcript, and leaves /todos able to show the plan.
// Setting it back through /config brings the strip back without a restart.
func TestShowPlanOffHidesTheStrip(t *testing.T) {
	h := newHarness(t)
	h.withConfig(t, &config.Config{}, nil)
	list, _ := json.Marshal([]agent.Todo{
		{Text: "write the parser", Status: agent.TodoDoing},
		{Text: "ship", Status: "pending"},
	})
	h.m.opts.Agent.LogEvent(session.Event{Type: session.TypeTodoWrite, Extra: list})
	h.m.layout()
	if h.m.planHeight() == 0 || !strings.Contains(h.m.View(), "write the parser") {
		t.Fatalf("the strip is not shown by default: height %d", h.m.planHeight())
	}
	if _, err := h.m.applyConfigKV("show_plan", "false"); err != nil {
		t.Fatal(err)
	}
	h.m.layout()
	if h.m.planHeight() != 0 || strings.Contains(h.m.View(), "write the parser") {
		t.Fatalf("show_plan=false still draws the strip: height %d", h.m.planHeight())
	}
	h.m.openOverlay(overlayTodos)
	if !strings.Contains(h.m.View(), "write the parser") {
		t.Fatal("/todos lost the plan while the strip is hidden")
	}
	h.m.closeOverlay()
	if _, err := h.m.applyConfigKV("show_plan", "true"); err != nil {
		t.Fatal(err)
	}
	h.m.layout()
	if h.m.planHeight() == 0 {
		t.Fatal("show_plan=true did not bring the strip back")
	}
}
