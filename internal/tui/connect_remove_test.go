package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
)

func TestConnectCtrlDRemovesASavedProvider(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "config.json")
	old := config.Provider{Type: "openai", BaseURL: "http://old/v1", APIKey: "fake-old-key"}
	keep := config.Provider{Type: "openai", BaseURL: "http://keep/v1", APIKey: "fake-keep-key"}
	cfg := &config.Config{Provider: "keep", Model: "m", StrongModel: "big", Routes: map[string]string{"big": "old"},
		Providers: map[string]config.Provider{"keep": keep, "old": old}}
	h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{}, nil })
	h.m.opts.ConfigPath, h.m.opts.Provider = path, "keep"
	for _, n := range []string{"keep", "old"} {
		if err := config.UpdateProvider(path, n, cfg.Providers[n], ""); err != nil {
			t.Fatal(err)
		}
	}
	h.m.opts.Agent.SetStrongModel("big")
	h.keys("/connect")
	h.enter()
	ctrlD := tea.KeyMsg{Type: tea.KeyCtrlD}

	// The provider in use: no offer, and a plain refusal.
	if v := plain(h.m.View()); strings.Contains(v, "ctrl+d") {
		t.Fatalf("offered to remove the provider in use:\n%s", v)
	}
	h.update(ctrlD)
	if v := plain(h.m.View()); !strings.Contains(v, "keep is in use; switch to another provider first") {
		t.Fatalf("no refusal:\n%s", v)
	}

	h.update(tea.KeyMsg{Type: tea.KeyDown})
	if v := plain(h.m.View()); !strings.Contains(v, "ctrl+d remove") {
		t.Fatalf("no offer:\n%s", v)
	}
	h.update(ctrlD)
	if v := plain(h.m.View()); !strings.Contains(v, "remove old and its saved key? y/n") || strings.Contains(v, "fake-old-key") {
		t.Fatalf("no question:\n%s", v)
	}
	h.keys("n")
	if _, ok := cfg.Providers["old"]; !ok || h.m.connect.confirm != "" || h.m.connect.field.Value() != "" {
		t.Fatal("n did not keep it, or was typed into the search")
	}
	h.update(ctrlD)
	h.keys("y")
	data, _ := os.ReadFile(path)
	if _, ok := cfg.Providers["old"]; ok || strings.Contains(string(data), "fake-old-key") {
		t.Fatalf("old is still there:\n%s", data)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "removed old · also cleared the strong model, routes") {
		t.Fatalf("no outcome:\n%s", v)
	}
	if got := h.m.opts.Agent.StrongModelName(); got != "" {
		t.Errorf("the agent still escalates to %q", got)
	}
}

// On a preset there is nothing saved to remove: ctrl+d stays the search
// field's delete-forward.
func TestConnectCtrlDElsewhereEdits(t *testing.T) {
	h := newHarness(t)
	cfg := &config.Config{Provider: "fake", Model: "m", Providers: map[string]config.Provider{
		"fake": {Type: "openai", BaseURL: "http://fake", APIKey: "k0"},
	}}
	h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{}, nil })
	h.m.opts.ConfigPath = filepath.Join(t.TempDir(), "config.json")
	h.keys("/connect")
	h.enter()
	h.keys("openrouter")
	h.m.connect.field.CursorStart()
	h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if got := h.m.connect.field.Value(); got != "penrouter" || h.m.connect.confirm != "" {
		t.Fatalf("field = %q", got)
	}
}
