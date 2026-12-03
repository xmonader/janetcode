package tui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
)

// favHarness is a harness whose config has one provider, "fake", and
// whose session is on the model cur.
func favHarness(t *testing.T, cur string, favs ...string) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	cfg := &config.Config{Provider: "fake", Model: cur, FavoriteModels: favs, Providers: map[string]config.Provider{
		"fake": {Type: "openai", BaseURL: "http://fake", APIKey: "k"},
	}}
	path := h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{}, nil })
	h.m.opts.Agent.UpdateSettings(func(s *agent.Settings) { s.Model = cur })
	return h, path
}

func savedFavorites(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Favorites []string `json:"favorite_models"`
		Model     string   `json:"model"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Favorites
}

func TestModelFavToggleSavesAndRemoves(t *testing.T) {
	h, path := favHarness(t, "alpha")
	h.keys("/model fav")
	h.enter()
	if got := savedFavorites(t, path); len(got) != 1 || got[0] != "fake alpha" {
		t.Fatalf("saved favorites = %v, want [fake alpha]", got)
	}
	if !strings.Contains(h.m.status, "added to favorites") {
		t.Fatalf("status = %q", h.m.status)
	}
	h.keys("/model fav")
	h.enter()
	if got := savedFavorites(t, path); len(got) != 0 {
		t.Fatalf("the second /model fav should unmark it, saved %v", got)
	}
	if !strings.Contains(h.m.status, "removed from favorites") {
		t.Fatalf("status = %q", h.m.status)
	}
}

func TestModelFavNeedsAConfig(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Config = nil
	h.keys("/model fav")
	h.enter()
	if v := plain(h.m.View()); !strings.Contains(v, "favorite models need a config file") {
		t.Fatalf("no error without a config:\n%s", v)
	}
}

func TestNextFavoriteKeyCyclesAndWraps(t *testing.T) {
	h, path := favHarness(t, "alpha", "fake alpha", "fake beta", "fake gamma")
	altJ := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}, Alt: true}
	var seen []string
	for i := 0; i < 4; i++ {
		h.update(altJ)
		seen = append(seen, h.m.opts.Agent.Settings().Model)
	}
	if got := strings.Join(seen, ","); got != "beta,gamma,alpha,beta" {
		t.Fatalf("cycle = %s, want beta,gamma,alpha,beta", got)
	}
	// Cycling is for this session: the default model in the file is not
	// rewritten on every press.
	if data, _ := os.ReadFile(path); strings.Contains(string(data), `"model"`) {
		t.Fatalf("cycling saved a default model:\n%s", data)
	}
	h.keys("/model prev")
	h.enter()
	if got := h.m.opts.Agent.Settings().Model; got != "alpha" {
		t.Fatalf("/model prev from beta = %q, want alpha", got)
	}
}

func TestCycleFromANonFavoriteStartsAtTheEnds(t *testing.T) {
	h, _ := favHarness(t, "other", "fake alpha", "fake beta")
	h.m.cycleFavorite(1)
	if got := h.m.opts.Agent.Settings().Model; got != "alpha" {
		t.Fatalf("forward from a non-favorite = %q, want the first", got)
	}
	h.m.opts.Agent.UpdateSettings(func(s *agent.Settings) { s.Model = "other" })
	h.m.cycleFavorite(-1)
	if got := h.m.opts.Agent.Settings().Model; got != "beta" {
		t.Fatalf("backward from a non-favorite = %q, want the last", got)
	}
}

func TestCycleSkipsAnUnreachableFavorite(t *testing.T) {
	h, _ := favHarness(t, "alpha", "gone beta", "fake gamma", "bad entry here", "fake alpha")
	h.m.cycleFavorite(1)
	if got := h.m.opts.Agent.Settings().Model; got != "gamma" {
		t.Fatalf("model = %q, want gamma (the provider of beta is not configured)", got)
	}
}

func TestCycleReportsWhenNothingWorks(t *testing.T) {
	h, _ := favHarness(t, "alpha", "gone beta")
	h.m.cycleFavorite(1)
	if got := h.m.opts.Agent.Settings().Model; got != "alpha" {
		t.Fatalf("a failed cycle moved the model to %q", got)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "gone") || !strings.Contains(v, "not configured") {
		t.Fatalf("the failure should be shown:\n%s", v)
	}
}

func TestCycleWithNoFavoritesOrOnlyTheCurrentOne(t *testing.T) {
	h, _ := favHarness(t, "alpha")
	h.m.cycleFavorite(1)
	if !strings.Contains(h.m.status, "no favorite models yet") {
		t.Fatalf("status = %q", h.m.status)
	}
	h.m.opts.Config.FavoriteModels = []string{"fake alpha"}
	h.m.cycleFavorite(1)
	if !strings.Contains(h.m.status, "only favorite") || h.m.opts.Agent.Settings().Model != "alpha" {
		t.Fatalf("status = %q, model = %q", h.m.status, h.m.opts.Agent.Settings().Model)
	}
}

func TestCycleWaitsForARunningTurn(t *testing.T) {
	h, _ := favHarness(t, "alpha", "fake alpha", "fake beta")
	h.m.turn.running = true
	defer func() { h.m.turn.running = false }()
	h.m.cycleFavorite(1)
	if got := h.m.opts.Agent.Settings().Model; got != "alpha" {
		t.Fatalf("model changed under a running turn: %q", got)
	}
}

func TestModelPickerStarKeyTogglesFavorite(t *testing.T) {
	h := newHarness(t)
	cfg := &config.Config{Provider: "first", Model: "shared", Providers: map[string]config.Provider{
		"first":           {Type: "openai", APIKey: "first-key", Model: "shared"},
		"zai-coding-plan": {Type: "openai", APIKey: "env-key", Model: "glm-5"},
	}}
	path := h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{}, nil })
	h.m.openConnect(stepModel)
	h.keys("zai")
	h.keys("*")
	if v := h.m.connect.field.Value(); v != "zai" {
		t.Fatalf("* was typed into the search: %q", v)
	}
	if got := savedFavorites(t, path); len(got) != 1 || got[0] != "zai-coding-plan glm-5" {
		t.Fatalf("saved favorites = %v", got)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "★") {
		t.Fatalf("the starred row should show a star:\n%s", v)
	}
	h.keys("*")
	if got := savedFavorites(t, path); len(got) != 0 {
		t.Fatalf("a second * should unmark, saved %v", got)
	}
	if v := plain(h.m.View()); strings.Contains(v, "★") {
		t.Fatalf("the star should be gone:\n%s", v)
	}
	// esc still closes the dialog with the list untouched.
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.connect != nil {
		t.Fatal("esc should close the picker")
	}
}

func TestKeymapListsNextFavorite(t *testing.T) {
	h := newHarness(t)
	if v := h.m.helpText(); !strings.Contains(v, "alt+j switches to the next favorite model") {
		t.Fatalf("/help all does not name the key:\n%s", v)
	}
}
