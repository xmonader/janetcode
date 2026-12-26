package tui

import (
	"reflect"
	"regexp"

	tea "github.com/charmbracelet/bubbletea"
)

// A terminal sends a plain carriage return for Shift+Enter unless it is
// told otherwise. janetcode turns no keyboard protocol on: each one also
// re-encodes ctrl+c, esc and alt keys, which Bubble Tea v1 cannot read.
// It does read the sequences for this one key, sent by a terminal the user
// configured (see the manual) or by one whose protocol is already on.
// (ESC CR, the other common setting, arrives as alt+enter.)
//
// CSI 13;2u is the "CSI u" form and CSI 27;2;13~ xterm's modifyOtherKeys
// form; the modifier is 2 for shift, plus 64 for caps lock and 128 for
// num lock.
var shiftEnterRe = regexp.MustCompile(`^\x1b\[(13;(2|66|130|194)u|27;(2|66|130|194);13~)$`)

// isShiftEnter reports whether msg is Shift+Enter. Bubble Tea delivers a
// sequence it does not know as an unexported []byte type.
func isShiftEnter(msg tea.Msg) bool {
	v := reflect.ValueOf(msg)
	return v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 && shiftEnterRe.Match(v.Bytes())
}

// shiftEnter breaks the line where the composer is what takes typing; a
// dialog ignores it, so it can never answer one.
func (m *model) shiftEnter() {
	if mode := m.mode(); mode != modePrompt && mode != modeDeny {
		return
	}
	m.chord, m.status = "", ""
	m.keyNewline(tea.KeyMsg{})
}
