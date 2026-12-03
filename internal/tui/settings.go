package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/config"
)

// /settings is /config as a form: every key /config can set, with its
// current value, edited in place and saved together. The list of keys,
// what kind each is and what values it takes all come from config
// (config.Settings), and saving calls applyConfigKV, the function /config
// calls, so the form cannot accept a value /config would refuse or save
// one differently.

// overlaySettings is the form's overlay kind; the form itself is
// m.settings, which is non-nil exactly while the overlay is up.
const overlaySettings = "settings"

// settingField is one row of the form: the key, the value it had when the
// form opened or was last saved, and the value in the form now.
type settingField struct {
	config.Setting
	orig, val string
	err       string // why val would be refused; empty when it would be taken
}

func (f settingField) dirty() bool { return f.val != f.orig }

// settingsForm is the form's state: which row is highlighted, whether a
// text value is being typed, and whether esc has asked to discard.
type settingsForm struct {
	fields  []settingField
	idx     int
	editing bool
	edit    textinput.Model
	confirm bool   // "discard unsaved changes?" is up
	note    string // outcome of the last save, shown until the next key
}

func (f *settingsForm) dirtyCount() int {
	n := 0
	for _, fl := range f.fields {
		if fl.dirty() {
			n++
		}
	}
	return n
}

// settingsCommand is /settings.
func (m *model) settingsCommand() tea.Cmd {
	cfg := m.opts.Config
	if cfg == nil {
		m.transcript.errorf("settings: no config is loaded, so there is nothing to change")
		m.refresh(false)
		return nil
	}
	f := &settingsForm{}
	for _, s := range config.Settings(cfg) {
		v := config.SettingValue(cfg, s.Key)
		f.fields = append(f.fields, settingField{Setting: s, orig: v, val: v})
	}
	f.edit = textinput.New()
	f.edit.Prompt = ""
	m.settings = f
	m.openOverlay(overlaySettings)
	m.refresh(false)
	return nil
}

func (m *model) closeSettings() {
	m.settings = nil
	m.closeOverlay()
}

// cycle moves an enum to its next (or previous) choice, or flips a
// switch. A value that is not among the choices (an unset one the setter
// does not take) starts from the first.
func (f *settingField) cycle(delta int) {
	switch f.Kind {
	case config.SettingBool:
		if f.val == "true" {
			f.val = "false"
		} else {
			f.val = "true"
		}
	case config.SettingEnum:
		n := len(f.Choices)
		if n == 0 {
			return
		}
		i := -1
		for j, c := range f.Choices {
			if c == f.val {
				i = j
			}
		}
		if i < 0 {
			i = 0
			if delta < 0 {
				i = n - 1
			}
		} else {
			i = (i + delta + n) % n
		}
		f.val = f.Choices[i]
	}
}

// recheck re-validates a field's value the way saving will.
func (m *model) recheckSetting(f *settingField) {
	f.err = ""
	if !f.dirty() {
		return
	}
	if err := config.ValidateSetting(m.opts.Config, f.Key, f.val); err != nil {
		f.err = err.Error()
	}
}

// handleSettingsKey drives the form; every key is consumed.
func (m *model) handleSettingsKey(msg tea.KeyMsg) tea.Cmd {
	f := m.settings
	if f == nil { // closed under us: leave the overlay rather than loop on it
		m.closeOverlay()
		return nil
	}
	k := keyName(msg)
	f.note = ""
	switch {
	case f.confirm:
		switch k {
		case "y", "Y", "enter":
			m.closeSettings()
			m.note("settings: changes discarded")
		case "s", "S", "ctrl+s":
			f.confirm = false
			m.saveSettings()
		case "n", "N", "esc", "ctrl+c":
			f.confirm = false
		}
	case f.editing:
		m.settingsEditKey(msg, k)
	default:
		m.settingsListKey(msg, k)
	}
	if m.settings != nil {
		m.ov.idx = f.idx
	}
	m.refresh(false)
	return nil
}

// settingsListKey is the form while no text is being typed.
func (m *model) settingsListKey(msg tea.KeyMsg, k string) {
	f := m.settings
	fl := &f.fields[f.idx]
	switch k {
	case "esc", "ctrl+c":
		if f.dirtyCount() > 0 {
			f.confirm = true
			return
		}
		m.closeSettings()
	case "ctrl+s", "s":
		m.saveSettings()
	case "enter", " ", "space":
		if fl.Kind == config.SettingText || fl.Kind == config.SettingNumber {
			f.editing = true
			f.edit.SetValue(fl.val)
			f.edit.CursorEnd()
			f.edit.Focus()
			return
		}
		fl.cycle(1)
		m.recheckSetting(fl)
	case "right", "l":
		fl.cycle(1)
		m.recheckSetting(fl)
	case "left", "h":
		fl.cycle(-1)
		m.recheckSetting(fl)
	case "home":
		f.idx = 0
	case "end":
		f.idx = len(f.fields) - 1
	default:
		if next, ok := listMove(k, f.idx, len(f.fields), m.dialogStep(m.paneHeight()-4)); ok {
			f.idx = next
		}
	}
}

// settingsEditKey types into a text or number value. Enter keeps it if
// the setter would take it and says why not if it would not; esc drops
// the edit and leaves the field as it was.
func (m *model) settingsEditKey(msg tea.KeyMsg, k string) {
	f := m.settings
	fl := &f.fields[f.idx]
	switch k {
	case "esc", "ctrl+c":
		f.editing = false
		f.edit.Blur()
		m.recheckSetting(fl)
		return
	case "enter":
		text := strings.TrimSpace(f.edit.Value())
		if err := config.ValidateSetting(m.opts.Config, fl.Key, text); err != nil {
			fl.err = err.Error()
			return
		}
		fl.val = text
		fl.err = ""
		f.editing = false
		f.edit.Blur()
		return
	}
	f.edit, _ = f.edit.Update(msg)
	// Shown as you type, so a bad value is seen before enter.
	fl.err = ""
	if err := config.ValidateSetting(m.opts.Config, fl.Key, strings.TrimSpace(f.edit.Value())); err != nil {
		fl.err = err.Error()
	}
}

// saveSettings applies every changed field through applyConfigKV, the
// code /config runs. A field the setter would refuse stops the save
// before anything is written, so the form is never half applied by a
// mistake it could have shown; if a setter still fails (a file that
// cannot be written), the fields saved before it stay saved and the
// failure is shown on its row.
func (m *model) saveSettings() {
	f := m.settings
	for i := range f.fields {
		fl := &f.fields[i]
		m.recheckSetting(fl)
		if fl.err != "" {
			f.idx = i
			f.note = "fix " + fl.Key + " first: nothing was saved"
			return
		}
	}
	saved, failed := 0, 0
	for i := range f.fields {
		fl := &f.fields[i]
		if !fl.dirty() {
			continue
		}
		if _, err := m.applyConfigKV(fl.Key, fl.val); err != nil {
			fl.err = err.Error()
			if failed == 0 {
				f.idx = i
			}
			failed++
			continue
		}
		// Read back, so a value spelled "on" shows as what was stored.
		fl.val = config.SettingValue(m.opts.Config, fl.Key)
		fl.orig = fl.val
		saved++
	}
	switch {
	case failed > 0:
		f.note = fmt.Sprintf("saved %d, %d failed", saved, failed)
	case saved == 0:
		f.note = "nothing changed"
	default:
		m.closeSettings()
		m.note(fmt.Sprintf("settings: saved %d", saved))
	}
}

// settingShown is how a value reads in a row.
func settingShown(f settingField) string {
	if f.val == "" {
		return "(default)"
	}
	return f.val
}

// settingsView draws the form in the dialog box: one row per key, the
// edit line and the highlighted row's error under the list, and the key
// help last. It is sized the way the picker is, never narrower than
// pickerMinWidth, and every line is cut to the box.
func (m *model) settingsView(height int) string {
	f := m.settings
	if f == nil {
		return ""
	}
	w := max(min(dialogWidth, m.width-4), pickerMinWidth)
	inner := w - 4
	fit := func(s string) string { return truncateLine(s, inner) }
	title := "Settings"
	if n := f.dirtyCount(); n > 0 {
		title += fmt.Sprintf(" · %d unsaved", n)
	}
	head := []string{fit(m.styles.key.Render(title)), fit(m.styles.dim.Render("the same keys /config sets"))}
	head = append(head, "")

	keyW := 0
	for _, fl := range f.fields {
		keyW = max(keyW, lipgloss.Width(fl.Key))
	}
	keyW = min(keyW, max(inner/2-2, 8))
	items := make([][]string, len(f.fields))
	for i, fl := range f.fields {
		mark := "  "
		if i == f.idx {
			mark = m.styles.accent.Render("▸ ")
		}
		val := settingShown(fl)
		valStyle := m.styles.dim
		if fl.val != "" {
			valStyle = m.styles.key
		}
		if fl.Kind == config.SettingBool && fl.val != "" {
			val = "[" + map[bool]string{true: "x", false: " "}[fl.val == "true"] + "] " + fl.val
		}
		tag := ""
		switch {
		case fl.err != "":
			tag = m.styles.warn.Render(" !")
		case fl.dirty():
			tag = m.styles.warn.Render(" *")
		}
		name := pad(fl.Key, keyW)
		if i == f.idx {
			name = m.styles.selected.Render(name)
		}
		items[i] = []string{fit(mark + name + "  " + valStyle.Render(val) + tag)}
	}

	var foot []string
	foot = append(foot, "")
	cur := f.fields[f.idx]
	switch {
	case f.confirm:
		foot = append(foot, fit(m.styles.warn.Render(fmt.Sprintf("discard %d unsaved change(s)?", f.dirtyCount()))))
		foot = append(foot, fit(m.styles.faint.Render("y discard · n keep editing · s save")))
	default:
		if f.editing {
			foot = append(foot, fit(m.styles.accent.Render("› ")+cur.Key+" = "+f.edit.Value()+m.styles.accent.Render("▏")))
		}
		if f.note != "" {
			foot = append(foot, fit(m.styles.warn.Render(f.note)))
		}
		switch {
		case cur.err != "":
			foot = append(foot, fit(m.styles.warn.Render(cur.err)))
		case f.note == "" && cur.Kind == config.SettingEnum && len(cur.Choices) > 0:
			foot = append(foot, fit(m.styles.faint.Render("one of: "+settingChoices(cur))))
		}
		help := "↑↓ move · space/enter change · s save · esc close"
		if f.editing {
			help = "enter keep · esc cancel the edit"
		}
		foot = append(foot, fit(m.styles.faint.Render(help)))
	}
	// listBox windows the rows by m.ov.idx.
	m.ov.idx = f.idx
	return m.listBox(height, w, head, items, foot)
}

// settingChoices lists an enum's values, with "" spelled as the default.
func settingChoices(f settingField) string {
	parts := make([]string, len(f.Choices))
	for i, c := range f.Choices {
		if c == "" {
			c = "(default)"
		}
		parts[i] = c
	}
	return strings.Join(parts, ", ")
}
