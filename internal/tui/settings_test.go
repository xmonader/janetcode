package tui

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/llm"
)

var (
	ctrlS     = tea.KeyMsg{Type: tea.KeyCtrlS}
	spaceKey  = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	rightKey  = tea.KeyMsg{Type: tea.KeyRight}
	backspace = tea.KeyMsg{Type: tea.KeyBackspace}
)

// settingsHarness is a harness with a config on disk, with /settings open.
func settingsHarness(t *testing.T, cfg *config.Config) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	path := h.withConfig(t, cfg, func(*config.Config) (llm.Provider, error) { return &listing{}, nil })
	h.keys("/settings")
	h.enter()
	if h.m.settings == nil || h.m.mode() != modeOverlay {
		t.Fatalf("/settings did not open the form: mode %v\n%s", h.m.mode(), plain(h.m.View()))
	}
	return h, path
}

// onSetting puts the highlight on a key, as arrow presses would.
func onSetting(t *testing.T, h *harness, key string) {
	t.Helper()
	for i, f := range h.m.settings.fields {
		if f.Key == key {
			h.m.settings.all = h.m.settings.all || i >= h.m.settings.rows()
			h.m.settings.idx = i
			h.m.ov.idx = i
			return
		}
	}
	t.Fatalf("no setting %q in the form", key)
}

func settingNamed(h *harness, key string) settingField {
	for _, f := range h.m.settings.fields {
		if f.Key == key {
			return f
		}
	}
	return settingField{}
}

func baseConfig() *config.Config {
	return &config.Config{Provider: "fake", Model: "m", MaxTokens: 2048}
}

func TestSettingsFormListsEveryConfigKeyWithItsValue(t *testing.T) {
	h, _ := settingsHarness(t, baseConfig())
	if got, want := len(h.m.settings.fields), len(config.SettableKeys); got != want {
		t.Fatalf("form has %d rows, /config sets %d keys", got, want)
	}
	if f := settingNamed(h, "model"); f.val != "m" {
		t.Errorf("model shows %q", f.val)
	}
	if f := settingNamed(h, "max_tokens"); f.val != "2048" {
		t.Errorf("max_tokens shows %q", f.val)
	}
	onSetting(t, h, "max_tokens")
	view := plain(h.m.View())
	for _, want := range []string{"Settings", "max_tokens", "2048"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
}

func TestSettingsNeedsALoadedConfig(t *testing.T) {
	h := newHarness(t) // fakeOptions carries no config
	h.keys("/settings")
	h.enter()
	if h.m.settings != nil || h.m.mode() != modePrompt {
		t.Fatal("the form opened with no config to edit")
	}
	if !strings.Contains(plain(h.m.View()), "no config is loaded") {
		t.Errorf("no explanation:\n%s", plain(h.m.View()))
	}
}

func TestSettingsBoolToggleSavesThroughConfigPath(t *testing.T) {
	h, path := settingsHarness(t, baseConfig())
	onSetting(t, h, "auto_approve")
	h.update(spaceKey)
	if f := settingNamed(h, "auto_approve"); f.val != "true" || !f.dirty() {
		t.Fatalf("space did not toggle: %+v", f)
	}
	if h.m.opts.Config.AutoApprove {
		t.Fatal("toggling changed the config before it was saved")
	}
	h.update(ctrlS)
	if !h.m.opts.Config.AutoApprove || !h.m.opts.Agent.Settings().AutoApprove {
		t.Fatalf("save did not reach the config and the live agent: cfg=%v", h.m.opts.Config.AutoApprove)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"auto_approve": true`) {
		t.Fatalf("config file after save: %q (%v)", data, err)
	}
	if h.m.settings != nil || h.m.mode() != modePrompt {
		t.Fatal("form still open after a clean save")
	}
}

func TestSettingsSaveRunsTheSameSideEffectsAsConfig(t *testing.T) {
	// vim_mode is mirrored into the interface by /config; the form must
	// do it too, which only holds if both call one function.
	h, _ := settingsHarness(t, baseConfig())
	onSetting(t, h, "vim_mode")
	h.update(spaceKey)
	h.update(ctrlS)
	if !h.m.vim.on {
		t.Fatal("saving vim_mode in the form did not turn vim mode on")
	}
}

func TestSettingsEnumCyclesAndSaves(t *testing.T) {
	cfg := baseConfig()
	h, _ := settingsHarness(t, cfg)
	onSetting(t, h, "effort")
	if f := settingNamed(h, "effort"); f.val != "" {
		t.Fatalf("effort starts at %q", f.val)
	}
	h.update(rightKey) // from the default to the first tier
	first := settingNamed(h, "effort").val
	if first != "low" {
		t.Fatalf("first step is %q, want low", first)
	}
	h.update(rightKey)
	h.update(tea.KeyMsg{Type: tea.KeyLeft})
	if got := settingNamed(h, "effort").val; got != "low" {
		t.Fatalf("left did not go back: %q", got)
	}
	h.update(ctrlS)
	if cfg.Effort != "low" || h.m.opts.Agent.Settings().Effort != "low" {
		t.Fatalf("effort not applied: cfg=%q agent=%q", cfg.Effort, h.m.opts.Agent.Settings().Effort)
	}
}

func TestSettingsNumberValidationShownInlineAndEnterRefusesIt(t *testing.T) {
	cfg := baseConfig()
	h, path := settingsHarness(t, cfg)
	onSetting(t, h, "max_tokens")
	h.enter() // start editing
	if !h.m.settings.editing {
		t.Fatal("enter did not start editing a number")
	}
	for range "2048" {
		h.update(backspace)
	}
	h.keys("abc")
	view := plain(h.m.View())
	if !strings.Contains(view, "positive integer") {
		t.Fatalf("validation error not shown while typing:\n%s", view)
	}
	h.enter()
	if !h.m.settings.editing || settingNamed(h, "max_tokens").val != "2048" {
		t.Fatal("enter accepted an invalid number")
	}
	// Fix it: the error clears and enter keeps the value.
	for range "abc" {
		h.update(backspace)
	}
	h.keys("4096")
	if f := settingNamed(h, "max_tokens"); f.err != "" {
		t.Fatalf("error left on a valid value: %q", f.err)
	}
	h.enter()
	if h.m.settings.editing || settingNamed(h, "max_tokens").val != "4096" {
		t.Fatalf("valid number not kept: %+v", settingNamed(h, "max_tokens"))
	}
	h.update(ctrlS)
	if cfg.MaxTokens != 4096 {
		t.Fatalf("max_tokens = %d after save", cfg.MaxTokens)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "4096") {
		t.Fatalf("config file: %q", data)
	}
}

func TestSettingsEscapeWhileEditingKeepsTheOldValue(t *testing.T) {
	h, _ := settingsHarness(t, baseConfig())
	onSetting(t, h, "model")
	h.enter()
	h.keys("-other")
	h.update(esc)
	if h.m.settings == nil || h.m.settings.editing {
		t.Fatal("esc while editing should end the edit, not the form")
	}
	if f := settingNamed(h, "model"); f.val != "m" || f.dirty() {
		t.Fatalf("model changed by an abandoned edit: %+v", f)
	}
}

func TestSettingsCleanEscapeClosesAtOnce(t *testing.T) {
	h, _ := settingsHarness(t, baseConfig())
	h.update(esc)
	if h.m.settings != nil || h.m.mode() != modePrompt {
		t.Fatal("esc on an untouched form did not close it")
	}
}

func TestSettingsDirtyEscapeAsksAndDiscardWritesNothing(t *testing.T) {
	cfg := baseConfig()
	h, path := settingsHarness(t, cfg)
	onSetting(t, h, "auto_approve")
	h.update(spaceKey)
	h.update(esc)
	if h.m.settings == nil || !h.m.settings.confirm {
		t.Fatal("esc with unsaved changes closed without asking")
	}
	if !strings.Contains(plain(h.m.View()), "discard 1 unsaved") {
		t.Fatalf("confirm not drawn:\n%s", plain(h.m.View()))
	}
	h.keys("n") // keep editing
	if h.m.settings == nil || h.m.settings.confirm || !settingNamed(h, "auto_approve").dirty() {
		t.Fatal("n should return to the form with the change intact")
	}
	h.update(esc)
	h.keys("y")
	if h.m.settings != nil || h.m.mode() != modePrompt {
		t.Fatal("y did not discard and close")
	}
	if cfg.AutoApprove || h.m.opts.Agent.Settings().AutoApprove {
		t.Fatal("discarded change was applied")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("discarding wrote the config file")
	}
}

func TestSettingsConfirmCanSaveInstead(t *testing.T) {
	cfg := baseConfig()
	h, _ := settingsHarness(t, cfg)
	onSetting(t, h, "auto_approve")
	h.update(spaceKey)
	h.update(esc)
	h.keys("s")
	if !cfg.AutoApprove {
		t.Fatal("s at the discard prompt did not save")
	}
}

func TestSettingsSaveFailureStaysOpenAndShowsTheError(t *testing.T) {
	cfg := baseConfig()
	h, _ := settingsHarness(t, cfg)
	// A directory is not a file the config can be written to.
	h.m.opts.ConfigPath = t.TempDir()
	onSetting(t, h, "auto_approve")
	h.update(spaceKey)
	h.update(ctrlS)
	if h.m.settings == nil {
		t.Fatal("form closed although the save failed")
	}
	f := settingNamed(h, "auto_approve")
	if f.err == "" || !f.dirty() {
		t.Fatalf("failure not kept on the row: %+v", f)
	}
	if view := plain(h.m.View()); !strings.Contains(view, "save config") || !strings.Contains(view, "1 failed") {
		t.Fatalf("failure not shown:\n%s", view)
	}
}

func TestSettingsSaveWithNothingChangedSaysSo(t *testing.T) {
	h, _ := settingsHarness(t, baseConfig())
	h.update(ctrlS)
	if h.m.settings == nil || h.m.settings.note != "nothing changed" {
		t.Fatalf("note = %q", h.m.settings.note)
	}
}

func TestSettingsRefusedValueBlocksTheWholeSave(t *testing.T) {
	cfg := baseConfig()
	h, _ := settingsHarness(t, cfg)
	onSetting(t, h, "auto_approve")
	h.update(spaceKey)
	// A field the setter refuses, put there as a policy lock would.
	for i := range h.m.settings.fields {
		if h.m.settings.fields[i].Key == "max_tokens" {
			h.m.settings.fields[i].val = "-1"
		}
	}
	h.update(ctrlS)
	if cfg.AutoApprove {
		t.Fatal("part of the form was saved although a field is invalid")
	}
	if !strings.Contains(h.m.settings.note, "fix max_tokens first") {
		t.Fatalf("note = %q", h.m.settings.note)
	}
}

func TestSettingsDrawsInNarrowAndShortWindows(t *testing.T) {
	for _, size := range [][2]int{{1, 5}, {8, 8}, {16, 10}, {24, 12}, {40, 24}} {
		w, hgt := size[0], size[1]
		h, _ := settingsHarness(t, baseConfig())
		h.update(tea.WindowSizeMsg{Width: w, Height: hgt})
		for _, key := range []string{"model", "auto_approve", "effort"} {
			onSetting(t, h, key)
			h.update(rightKey)
		}
		onSetting(t, h, "model")
		h.enter() // the edit line is the widest thing the form draws
		h.keys("a-rather-long-model-identifier-that-cannot-fit")
		for i, l := range strings.Split(plain(h.m.View()), "\n") {
			if lw := lipgloss.Width(l); lw > max(w, pickerMinWidth) {
				t.Errorf("%dx%d: line %d is %d wide: %q", w, hgt, i, lw, l)
			}
		}
		if n := strings.Count(plain(h.m.View()), "\n") + 1; n > hgt {
			t.Errorf("%dx%d: view is %d lines", w, hgt, n)
		}
	}
}

func TestSettingsListScrollsToTheHighlight(t *testing.T) {
	h, _ := settingsHarness(t, baseConfig())
	h.update(tea.WindowSizeMsg{Width: 60, Height: 14})
	last := h.m.settings.fields[len(h.m.settings.fields)-1].Key
	h.keys("a")
	h.update(tea.KeyMsg{Type: tea.KeyEnd})
	if view := plain(h.m.View()); !strings.Contains(view, last) {
		t.Fatalf("last key %q not on screen after end:\n%s", last, view)
	}
	h.update(tea.KeyMsg{Type: tea.KeyHome})
	first := h.m.settings.fields[0].Key
	if view := plain(h.m.View()); !strings.Contains(view, first) {
		t.Fatalf("first key %q not on screen after home:\n%s", first, view)
	}
}

// /settings opens on a few settings in plain words; "a" lists every key.
func TestSettingsOpensOnTheFewThatMatter(t *testing.T) {
	h, path := settingsHarness(t, baseConfig())
	view := plain(h.m.View())
	for _, p := range plainSettings {
		if f := settingNamed(h, p.key); f.plain.name == "" {
			t.Errorf("%s is not a setting", p.key)
		}
		if !strings.Contains(view, p.name) {
			t.Errorf("no %q in:\n%s", p.name, view)
		}
	}
	for _, jargon := range []string{"advisor_mode", "auto_approve", "(default)"} {
		if strings.Contains(view, jargon) {
			t.Errorf("%q in:\n%s", jargon, view)
		}
	}
	h.keys("a")
	if v := plain(h.m.View()); !strings.Contains(v, "auto_approve") || h.m.settings.rows() != len(config.SettableKeys) {
		t.Fatalf("a did not list every key:\n%s", v)
	}
	h.keys("a")
	// Memory is on while unset, so the first press turns it off.
	onSetting(t, h, "memory")
	if v := settingShown(settingNamed(h, "memory")); v != "on" {
		t.Fatalf("unset memory shows %q", v)
	}
	h.update(spaceKey)
	h.update(ctrlS)
	if data, _ := os.ReadFile(path); !strings.Contains(strings.ReplaceAll(string(data), " ", ""), `"memory":false`) {
		t.Fatalf("saved %s", data)
	}
}
