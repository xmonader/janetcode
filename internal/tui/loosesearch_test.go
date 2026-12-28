package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
)

func rowNames(rows []row) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.name)
	}
	return strings.Join(out, " ")
}

func TestLooseRowsOnlyWhenNothingMatches(t *testing.T) {
	src := []row{
		{section: "a", key: "claude-sonnet", name: "claude-sonnet"},
		{section: "b", key: "gpt-mini sonet", name: "gpt-mini"},
		{section: "a", key: "claude-opus", name: "claude-opus"},
		{section: "b", key: "claude-sonnet-x", name: "claude-sonnet-x"},
	}
	for query, want := range map[string]struct {
		rows    string
		guessed bool
	}{
		"":       {"claude-sonnet gpt-mini claude-opus claude-sonnet-x", false},
		"sonet":  {"gpt-mini", false}, // a word match keeps the guesses out
		"cldsnt": {"claude-sonnet claude-sonnet-x", true},
		"sonnte": {"claude-sonnet claude-sonnet-x", true},
		"qqqq":   {"", false},
	} {
		out, guessed := looseRows(src, query)
		if got := rowNames(out); got != want.rows || guessed != want.guessed {
			t.Errorf("%q = %q (guessed %v), want %q", query, got, guessed, want.rows)
		}
	}
}

// In the model step a guess must not take the place of a model id the
// person typed in full.
func TestModelStepEnterWithGuesses(t *testing.T) {
	models := []llm.ModelInfo{{ID: "claude-sonnet"}, {ID: "gpt-4-preview"}, {ID: "vendor/old-model"}}
	for _, tc := range []struct {
		typed, help, want string
		keys              []tea.KeyType
	}{
		{typed: "sonet", help: "enter uses claude-sonnet", want: "claude-sonnet"},
		{typed: "cldsnt", help: "enter uses claude-sonnet", want: "claude-sonnet"},
		// The typed text is still reachable for a plain word.
		{typed: "sonet", want: "sonet", keys: []tea.KeyType{tea.KeyUp}},
		{typed: "gpt-9-preview", help: `enter uses "gpt-9-preview" as the model id · ↓ guesses`, want: "gpt-9-preview"},
		{typed: "vendor/new-model", want: "vendor/new-model"},
		{typed: "gpt-9-preview", help: `enter uses "gpt-9-preview"`, want: "gpt-4-preview", keys: []tea.KeyType{tea.KeyDown}},
		{typed: "zzzz", help: `enter uses "zzzz" as the model id`, want: "zzzz"},
	} {
		h := newHarness(t)
		cfg := &config.Config{Provider: "fake", Model: "m", Providers: map[string]config.Provider{
			"fake": {Type: "openai", BaseURL: "http://fake", APIKey: "k0"},
		}}
		h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{models: models}, nil })
		h.m.openConnect(stepModel)
		h.update(modelsMsg{gen: h.m.connect.gen, provider: "fake", models: models})
		h.keys(tc.typed)
		for _, k := range tc.keys {
			h.update(tea.KeyMsg{Type: k})
		}
		if v := plain(h.m.View()); tc.help != "" && len(tc.keys) == 0 && !strings.Contains(v, tc.help) {
			t.Errorf("%q: no %q in\n%s", tc.typed, tc.help, v)
		}
		h.enter()
		if got := h.m.opts.Agent.Settings().Model; got != tc.want {
			t.Errorf("%q then %v used %q, want %q", tc.typed, tc.keys, got, tc.want)
		}
	}
}

func TestMatchedLettersAreUnderlined(t *testing.T) {
	old := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	base := lipgloss.NewStyle().Bold(true)
	words := []string{"big"}
	lipgloss.SetColorProfile(termenv.ANSI256)
	got := markHits("模型-Big   ", words, base)
	if plain(got) != "模型-Big   " || lipgloss.Width(got) != lipgloss.Width("模型-Big   ") {
		t.Errorf("text or width changed: %q", got)
	}
	if got == base.Render("模型-Big   ") || !strings.Contains(got, "4") {
		t.Errorf("nothing underlined: %q", got)
	}
	lipgloss.SetColorProfile(termenv.Ascii)
	if got := markHits("模型-Big", words, base); got != "模型-Big" {
		t.Errorf("with styles off: %q", got)
	}
}
