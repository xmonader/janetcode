package tui

import (
	"fmt"
	"github.com/xmonader/janetcode/internal/slash"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/hints"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// cycleMode is shift+tab: ask → plan → auto → yolo → ask. /edits and
// /readonly stay explicit commands so they are not stolen by the cycle.
func (m *model) cycleMode() {
	ag := m.opts.Agent
	if ag == nil {
		return
	}
	switch cur := ag.Settings(); {
	case cur.PlanMode:
		ag.SetPlanMode(false)
		ag.UpdateSettings(func(s *agent.Settings) { s.ReadOnly, s.AutoApprove, s.AutoMode = false, false, true })
	case cur.AutoMode:
		ag.UpdateSettings(func(s *agent.Settings) { s.AutoMode, s.AutoApprove = false, true })
	case cur.AutoApprove:
		ag.UpdateSettings(func(s *agent.Settings) { s.AutoApprove, s.AutoMode = false, false })
	default:
		ag.UpdateSettings(func(s *agent.Settings) { s.AutoApprove, s.AutoMode = false, false })
		ag.SetPlanMode(true)
	}
	m.noteMode()
	m.refresh(false)
}

// typedKeyNames are the key names bubbletea gives a key press that a
// person can also type as a word. bubbles' key.Matches compares only
// KeyMsg.String(), so a run of typed characters that happens to spell
// one of these is indistinguishable from the key itself.
var typedKeyNames = map[string]bool{
	"up": true, "down": true, "left": true, "right": true,
	"home": true, "end": true, "insert": true, "delete": true,
	"pgup": true, "pgdown": true, "tab": true, "enter": true,
	"esc": true, "backspace": true, "space": true, "runes": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true,
	"f6": true, "f7": true, "f8": true, "f9": true, "f10": true,
	"f11": true, "f12": true,
}

// typedAsKey reports whether a run of typed characters would be taken
// for a key press by anything that switches on KeyMsg.String().
func typedAsKey(msg tea.KeyMsg) bool {
	return msg.Type == tea.KeyRunes && !msg.Alt && len(msg.Runes) > 1 &&
		typedKeyNames[string(msg.Runes)]
}

// keyName is the name to switch on for one key press. Bubbletea splits
// typed text into runs of runes between spaces and delivers each run as
// one KeyRunes message whose String() is the text itself, so the words
// "right", "left", "up", "down", "home", "end", "enter", "esc" and
// "delete" used to arrive as those keys: the word disappeared from the
// prompt, the cursor jumped, or ↑ pulled in a history entry in the
// middle of a sentence. Typed text of more than one rune is never a key
// name, so it falls through to the textarea.
func keyName(msg tea.KeyMsg) string {
	if msg.Type == tea.KeyRunes && !msg.Alt && len(msg.Runes) > 1 {
		return ""
	}
	return msg.String()
}

// handleKey routes one key press. The modals and the permission prompt
// each take the whole keyboard while they are up; outside them the key
// table below says what a key does, and a key with no entry falls
// through to the textarea.
func (m *model) handleKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.dvHeld(msg) {
		return nil, true
	}
	if mode := m.mode(); mode != modePrompt {
		cmd, ok := modeKeys[mode](m, msg)
		if ok || mode != modeSearch || m.hsearch != nil {
			return cmd, ok
		}
		// The search closed on a key it has no use for: that key goes on
		// to do what it does at the prompt.
	}
	if msg.Paste {
		// A paste is text, never the second key of a chord.
		if m.chord != "" {
			m.chord, m.status = "", ""
		}
		// Every paste is cleaned, not only the big ones: the textarea
		// turns \r and \n each into a line break, so text copied with
		// CRLF line endings arrived double-spaced.
		raw := string(msg.Runes)
		text := cleanPaste(raw)
		if pasteAmbiguous(raw) {
			return m.ambiguousPaste(raw)
		}
		m.ambPaste = nil
		if bigPaste(text) {
			return m.chipPaste(text)
		}
		// Through the textarea's own update, which scrolls it to the
		// cursor; InsertString alone left a long paste showing its head.
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
		m.layout()
		m.refresh(false)
		return cmd, true
	}
	name := keyName(msg)
	if m.chord != "" {
		// The second key of a chord: whatever it is, the chord ends here,
		// and a key that completes nothing is not typed either.
		first := m.chord
		m.chord = ""
		if a, ok := m.keys.Lookup(first + " " + name); ok {
			return m.runAction(a, msg)
		}
		m.status = first + " " + name + " is not bound · /help keys lists the keys"
		m.refresh(false)
		return nil, true
	}
	if m.keys.IsPrefix(name) {
		m.chord = name
		m.status = name + " …"
		m.refresh(false)
		return nil, true
	}
	if cmd, ok := m.vimKey(msg); ok {
		return cmd, true
	}
	if a, ok := m.keys.Lookup(name); ok {
		return m.runAction(a, msg)
	}
	if act, ok := fixedKeys[name]; ok {
		return act(m, msg)
	}
	return nil, false
}

// modeKeys is which handler reads the keyboard in each mode. Every mode
// but modePrompt has exactly one entry, and TestEveryModeHasAKeyHandler
// says so, because a mode with no entry would panic on the next press.
var modeKeys = map[uiMode]keyAction{
	modeAsk:     (*model).handleAskKey,
	modeSecret:  (*model).handleSecretKey,
	modeHold:    (*model).handleHoldKey,
	modeOverlay: (*model).handleOverlayKey,
	modePicker:  (*model).handlePickerKey,
	modeConnect: (*model).handleConnectKey,
	modeWizard:  (*model).handleWizardKey,
	modeDeny:    (*model).handleDenyKey,
	modeApprove: (*model).handlePendingKey,
	modeSearch:  (*model).handleSearchKey,
	modeFind:    (*model).handleFindKey,
	modeShell:   (*model).handleShellInputKey,
	modeDiff:    (*model).handleDiffViewKey,
}

// chipPaste turns a file dropped into the prompt into one chip. It is
// one thing, not two hundred lines to scroll past; submit puts it back.
// ambiguousPaste is a paste whose carriage-return pairs may be CRLF line
// ends (tmux's paste-buffer without -r sends each line feed as a carriage
// return) or blank lines: the bytes are the same either way. It is read
// as line ends, and the same paste again at once reads it the other way,
// so neither reading is lost.
type ambiguousPaste struct {
	raw, before, after string
	pairs              bool
	at                 time.Time
}

func (m *model) ambiguousPaste(raw string) (tea.Cmd, bool) {
	pairs := true
	before := m.input.Value()
	flip := false
	if a := m.ambPaste; a != nil && a.raw == raw && before == a.after && time.Since(a.at) < 10*time.Second {
		// The same paste again: read the first one the other way instead.
		pairs, before, flip = !a.pairs, a.before, true
	}
	text := cleanPasteAs(raw, pairs)
	insert := text
	if bigPaste(text) {
		insert = m.storePaste(text)
	}
	if flip {
		// Where the first paste went: what before and after share ahead of it.
		pos := len(commonPrefix(before, m.ambPaste.after))
		m.input.SetValue(before[:pos] + insert + before[pos:])
		m.input.CursorEnd()
	} else {
		m.input.InsertString(insert)
	}
	m.layout()
	m.ambPaste = &ambiguousPaste{raw: raw, before: before, after: m.input.Value(), pairs: pairs, at: time.Now()}
	if pairs {
		m.status = "paired line breaks read as one each · paste again for blank lines"
	} else {
		m.status = "paired line breaks kept as blank lines · paste again for single ones"
	}
	m.refresh(false)
	return nil, true
}

func (m *model) chipPaste(text string) (tea.Cmd, bool) {
	m.input.InsertString(m.storePaste(text))
	m.layout()
	m.notice.flash(fmt.Sprintf("pasted %s as a chip · it is sent in full", textfmt.Plural(strings.Count(text, "\n")+1, "line")))
	// A bracketed paste is one event, not a keystroke: the whole text
	// arrives at once, which is the moment @path is worth knowing about.
	m.observePaste(text)
	m.refresh(false)
	return nil, true
}

// handleDenyKey collects the optional reason for a denial: enter sends
// it, esc denies silently, anything else is text. Closing the prompt
// clears the reason and puts back whatever was being typed before it.
func (m *model) handleDenyKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	switch keyName(msg) {
	case "enter":
		m.answer(agent.Deny, strings.TrimSpace(m.input.Value()))
	case "esc":
		m.answer(agent.Deny, "")
	case "ctrl+c":
		// As c at the prompt: the whole turn stops, and the prompts
		// behind this one from the same turn are not put up.
		m.answer(agent.Deny, agent.CancelledReason)
		m.cancelTurn()
		m.nextPermission()
	default:
		if msg.Paste {
			// Cleaned as the prompt cleans one: as the terminal sends it,
			// a CRLF paste doubled every line break and kept its colours.
			m.input.InsertString(cleanPaste(string(msg.Runes)))
			m.layout()
			m.refresh(false)
			return nil, true
		}
		return nil, false // let the textarea take it
	}
	return nil, true
}

// handlePendingKey answers the permission prompt. Every key is consumed:
// a run of characters typed at a prompt is ignored as a whole rather
// than answering with its first letter.
func (m *model) handlePendingKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.typedThrough(msg) {
		return nil, true
	}
	switch keyName(msg) {
	case "enter":
		return m.takeChoice()
	case "up":
		m.moveChoice(-1)
	case "down":
		m.moveChoice(1)
	case "y", "Y":
		m.answer(agent.Allow, "")
	case "a", "A":
		m.answer(agent.AllowSession, "")
	case "r", "R":
		if m.pending.call.Rule == "" {
			break // no rule is offered for this call
		}
		m.noteUse("r")
		m.answer(agent.AllowAlways, "")
	case "e", "E":
		// The proposed file in $VISUAL/$EDITOR; answers nothing by
		// itself. Only an edit_file or write_file call carries one.
		if m.canEditProposal() {
			return m.keyEditProposal(), true
		}
	case "left", "shift+tab":
		// Along the ladder of rules r could save (see perm.SuggestLadder):
		// left narrows, right widens. Both are free here — the prompt has
		// the whole keyboard — and neither answers anything by itself.
		m.moveRung(-1)
		m.refresh(false)
	case "right", "tab":
		m.moveRung(1)
		m.refresh(false)
	case "n", "N":
		// Ask why so the model can adapt; enter with nothing skips.
		m.denying = true
		m.input.Reset()
		m.turn.setPhase("waiting for your reason")
		m.layout()
		m.refresh(false)
	case "esc":
		m.answer(agent.Deny, "")
	case "c", "C", "ctrl+c":
		// Not just this call: the whole turn stops here.
		m.answer(agent.Deny, agent.CancelledReason)
		m.cancelTurn()
		m.nextPermission() // only a caller outside the turn is still waiting
	case "ctrl+o":
		// At a prompt ctrl+o is about this one call, not the session.
		if e := m.transcript.findTool(m.pending.call.ID); e != nil {
			e.expanded, e.final = !e.expanded, false
		}
		m.refresh(false)
	case "pgup", "pgdown":
		return m.scroll(msg), true
	default:
		// Reading back through the turn before answering.
		switch a, _ := m.keys.Lookup(keyName(msg)); a {
		case keymap.PromptPrev:
			return m.keyPromptPrev(msg)
		case keymap.PromptNext:
			return m.keyPromptNext(msg)
		}
	}
	return nil, true
}

// keyAction handles one key press at the ordinary prompt. It is given
// the whole press because a few entries share a handler, and one of them
// hands the press on to the viewport. It reports whether it took the key; not taking it hands the press to the textarea, which
// is how a key that is only a shortcut in some states stays typeable in
// the others.
type keyAction func(*model, tea.KeyMsg) (tea.Cmd, bool)

// actionKeys is what each action does at the ordinary prompt — the same
// shape as the slash-command table, for the same reason: one long switch
// hid which keys existed, and every arm had to be read to find out. Which
// key runs which action is keymap's: its defaults and the config file's
// "keybindings" go through one resolution, so a rebound key and a
// default one reach the same handler. TestEveryActionHasAHandler keeps
// the two tables in step.
var actionKeys = map[keymap.Action]keyAction{
	keymap.Submit:         (*model).keyEnter,
	keymap.Newline:        (*model).keyNewline,
	keymap.Cancel:         (*model).keyEscape,
	keymap.Interrupt:      (*model).keyInterrupt,
	keymap.Quit:           (*model).keyEOF,
	keymap.Expand:         (*model).keyFold,
	keymap.Background:     (*model).keyBackground,
	keymap.ShellInput:     (*model).keyShellInput,
	keymap.Steer:          (*model).keySteer,
	keymap.Redraw:         (*model).keyClearScreen,
	keymap.ModeCycle:      (*model).keyCycleMode,
	keymap.Agents:         (*model).keyAgents,
	keymap.Effort:         (*model).keyCycleEffort,
	keymap.NextFavorite:   (*model).keyNextFavorite,
	keymap.PasteImage:     (*model).keyPasteImage,
	keymap.Complete:       (*model).keyComplete,
	keymap.HistoryPrev:    (*model).keyUp,
	keymap.HistoryNext:    (*model).keyDown,
	keymap.HistorySearch:  (*model).keyHistorySearch,
	keymap.ExternalEditor: (*model).keyExternalEditor,
	keymap.PageUp:         (*model).keyPageUp,
	keymap.PageDown:       (*model).keyPageDown,
	keymap.PromptPrev:     (*model).keyPromptPrev,
	keymap.PromptNext:     (*model).keyPromptNext,
	keymap.Find:           (*model).keyFind,
	keymap.Voice:          (*model).keyVoice,
	keymap.CopyCode:       (*model).keyCopyCode,
	keymap.Stash:          (*model).keyStash,
	keymap.UndoInput:      (*model).keyUndoInput,
	keymap.RedoInput:      (*model).keyRedoInput,
}

// fixedKeys are prompt keys that are not actions a user would move:
// backspace takes a paste chip whole, and is backspace everywhere.
var fixedKeys = map[string]keyAction{
	"backspace": (*model).keyBackspace,
	// ^H: what ctrl+backspace sends in most terminals, and backspace
	// itself in some. The textarea deletes a character for it either way.
	"ctrl+h": (*model).keyBackspace,
}

// keyNewline inserts a line break. The textarea has its own binding for
// it, which newModel points at the same keys; this is the path a key
// reaches when the table claims it first.
func (m *model) keyNewline(tea.KeyMsg) (tea.Cmd, bool) {
	m.input.InsertString("\n")
	m.layout()
	m.refresh(false)
	return nil, true
}

// keyInterrupt is ctrl+c in three stages: cancel a running turn, else
// clear typed text, else quit. A second press while a cancel is pending
// forces the quit.
func (m *model) keyInterrupt(msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.side != nil && m.side.running {
		m.cancelSide()
		return nil, true
	}
	if m.turn.running && !m.turn.cancelling {
		m.cancelTurn()
		return nil, true
	}
	if !m.turn.running && m.input.Value() != "" {
		// A line recalled as it was is already in the history.
		back := ""
		if !m.recalling() {
			m.hist.cleared = m.input.Value()
			back = keyed(m.keys.First(keymap.HistoryPrev), "%s brings it back")
		}
		m.input.Reset()
		// The browse ends: a later ↑ does not resume it, and esc has no
		// draft of it to restore.
		m.hist.leave()
		m.status = joinKept(" · ", "input cleared", back, keyName(msg)+" again to quit")
		m.quitArmedAt = time.Now()
		m.layout()
		m.refresh(false)
		return nil, true
	}
	// One press when idle arms the quit; a second within a couple of
	// seconds does it. An accidental ctrl+c must not close a session.
	if !m.turn.running && time.Since(m.quitArmedAt) > quitArmWindow {
		m.quitArmedAt = time.Now()
		m.status = keyName(msg) + " again to quit"
		m.refresh(false)
		return nil, true
	}
	return m.quit(), true
}

// keyEOF is ctrl+d: it quits, but only on an empty prompt.
func (m *model) keyEOF(tea.KeyMsg) (tea.Cmd, bool) {
	if m.input.Value() == "" {
		return m.quit(), true
	}
	return nil, false
}

// quit ends the session. The life context goes with it, so a turn or a
// background command still running is cancelled here rather than left to
// finish into a program that has gone; the window is already blank by
// then, so nothing it would have said is lost from the screen.
func (m *model) quit() tea.Cmd {
	m.quitting = true
	m.cancelLimit()
	m.endLife()
	return tea.Quit
}

// keyEscape cancels the turn, leaves the history, or clears the input,
// whichever applies first.
func (m *model) keyEscape(tea.KeyMsg) (tea.Cmd, bool) {
	waiting := m.cancelLimit()
	if waiting && !m.turn.running {
		m.status = "not continuing when the limit resets"
		m.refresh(false)
		return nil, true
	}
	if m.turn.running {
		m.cancelTurn()
		m.restoreQueued()
		return nil, true
	}
	if m.side != nil && m.side.running {
		m.cancelSide()
		return nil, true
	}
	if draft, ok := m.hist.cancel(); ok {
		m.setInput(draft)
		m.refresh(false)
		return nil, true
	}
	if m.input.Value() != "" {
		m.input.Reset()
		m.layout()
		m.refresh(false)
		return nil, true
	}
	if m.side != nil {
		return m.sideEscape(), true
	}
	// Idle with nothing typed: esc esc lists the earlier prompts, the
	// quick way back to before one.
	if cmd := m.escRewind(); cmd != nil {
		return cmd, true
	}
	return nil, false
}

// keyFold is ctrl+o: fold or unfold the whole of the last turn.
func (m *model) keyFold(msg tea.KeyMsg) (tea.Cmd, bool) {
	m.noteUse("ctrl+o")
	switch expanded, any := m.transcript.toggleLastTurn(); {
	case !any:
		m.status = "nothing folded in the last turn · /verbose expands every turn"
	case expanded:
		m.status = "expanded the last turn · " + keyName(msg) + " folds it again, click a line to fold one"
	default:
		m.status = "folded the last turn"
	}
	m.refresh(false)
	return nil, true
}

// keyBackspace takes a paste chip whole: the chip is one thing, so
// backspace takes all of it or none.
func (m *model) keyBackspace(tea.KeyMsg) (tea.Cmd, bool) {
	v := m.input.Value()
	if !pasteMarkerRe.MatchString(v) {
		return nil, false
	}
	loc := pasteMarkerRe.FindAllStringIndex(v, -1)
	if loc[len(loc)-1][1] != len(v) {
		return nil, false
	}
	if text, pos := m.vimText(); pos != len(text) {
		return nil, false // the cursor is on something else
	}
	m.input.SetValue(v[:loc[len(loc)-1][0]])
	m.input.CursorEnd()
	m.layout()
	m.refresh(false)
	return nil, true
}

// keyBackground is ctrl+g. A build or a test run that turns out to be
// long used to leave only waiting or cancelling. Promotion keeps the
// work: the command becomes a job, and the turn carries on.
func (m *model) keyBackground(tea.KeyMsg) (tea.Cmd, bool) {
	m.noteUse("ctrl+g")
	job, err := m.opts.Running.PromoteLatest()
	if err != nil {
		m.status = err.Error()
		m.refresh(false)
		return nil, true
	}
	m.note(fmt.Sprintf("moved to background as job %d · /jobs shows it", job))
	m.refresh(false)
	return nil, true
}

// keySteer is ctrl+s: say something to the turn that is running, rather
// than queueing it for the next one. The agent holds the note and hands
// it to the model before its next call.
func (m *model) keySteer(msg tea.KeyMsg) (tea.Cmd, bool) {
	text := strings.TrimSpace(m.input.Value())
	switch {
	case !m.turn.running:
		m.status = joinKept(" · ", keyName(msg)+" steers a running turn; there is none", keyed(m.keys.First(keymap.Submit), "%s sends"))
	case text == "":
		m.status = "type what the model should do differently, then " + keyName(msg)
	default:
		if m.holdIfSecret(text, false, m.sendSteer) {
			return nil, true
		}
		m.input.Reset()
		m.layout()
		return m.sendSteer(text), true
	}
	m.refresh(false)
	return nil, true
}

// sendSteer hands a typed line to the running turn; one whose turn ended
// while it was held is sent as a prompt.
func (m *model) sendSteer(text string) tea.Cmd {
	m.hist.remember(m.promptSafe(text))
	m.edits.reset() // undo must not bring a sent message, or its key, back
	if !m.turn.running {
		m.typedByHand(text)
		return m.submit(text)
	}
	m.noteUse("ctrl+s")
	m.steer(text)
	m.refresh(false)
	return nil
}

// steer hands text to the running turn.
func (m *model) steer(text string) {
	m.opts.Typed.Note(text)
	m.opts.Agent.Steer(m.inflatePastes(text))
	m.turn.steering = append(m.turn.steering, text)
}

func (m *model) keyClearScreen(tea.KeyMsg) (tea.Cmd, bool) { return tea.ClearScreen, true }

func (m *model) keyCycleMode(tea.KeyMsg) (tea.Cmd, bool) {
	m.noteUse("shift+tab")
	m.cycleMode()
	return nil, true
}

func (m *model) keyAgents(tea.KeyMsg) (tea.Cmd, bool) {
	m.noteUse("ctrl+t")
	m.agentsCommand("")
	m.refresh(false)
	return nil, true
}

// keyPasteImage is ctrl+v. Text paste arrives through the terminal on
// its own; ctrl+v grabs an image from the clipboard and attaches it as
// an @mention.
func (m *model) keyPasteImage(tea.KeyMsg) (tea.Cmd, bool) {
	m.noteUse("ctrl+v")
	m.pasteImage()
	return nil, true
}

func (m *model) keyComplete(tea.KeyMsg) (tea.Cmd, bool) {
	if !m.complete() {
		return nil, false
	}
	m.layout()
	m.refresh(false)
	return nil, true
}

// keyUp moves the completion highlight, takes back the last queued
// message, or steps up through the history, in that order.
func (m *model) keyUp(tea.KeyMsg) (tea.Cmd, bool) {
	if !m.recalling() && m.moveMenu(-1) {
		return nil, true
	}
	if m.turn.running && len(m.turn.queued) > 0 && m.input.Value() == "" {
		// Take the last queued message back to edit it: queued text was
		// unreachable until the turn ended.
		m.input.SetValue(m.turn.queued[len(m.turn.queued)-1])
		m.turn.queued = m.turn.queued[:len(m.turn.queued)-1]
		m.input.CursorEnd()
		m.layout()
		m.status = joinKept(" · ", "took the queued message back", joinKept(", ", keyed(m.keys.First(keymap.Submit), "%s queues it again"), keyed(m.keys.First(keymap.Steer), "%s steers this turn")))
		m.refresh(false)
		return nil, true
	}
	if m.input.Value() == "" && m.hist.cleared != "" {
		text := m.hist.cleared
		m.hist.cleared = ""
		m.status = "" // it said up would do this
		m.hist.leave()
		m.setInput(text)
		m.refresh(false)
		return nil, true
	}
	// Only from the top row: on a long line that wraps, ↑ first climbs
	// its screen rows, as it does between the lines of a multi-line one.
	if m.input.Line() == 0 && m.input.LineInfo().RowOffset == 0 {
		if text, ok := m.hist.back(m.input.Value()); ok {
			m.setInput(text)
			return nil, true
		}
	}
	return nil, false
}

func (m *model) keyDown(tea.KeyMsg) (tea.Cmd, bool) {
	if !m.recalling() && m.moveMenu(1) {
		return nil, true
	}
	if li := m.input.LineInfo(); m.input.Line() == m.input.LineCount()-1 && li.RowOffset+1 >= li.Height {
		if text, ok := m.hist.forward(m.input.Value()); ok {
			m.setInput(text)
			return nil, true
		}
	}
	return nil, false
}

// recalling reports whether the input is a history entry as ↑ or ↓
// recalled it. ↑ and ↓ then keep walking the history: a recalled
// "/help" opens the command menu, and the arrows used to move its
// highlight instead, so the history could not be walked past a command.
func (m *model) recalling() bool {
	h := &m.hist
	return h.idx < len(h.entries) && m.input.Value() == h.shown(h.idx)
}

// keyPageUp and keyPageDown page the transcript. With text in the input
// a ctrl key (ctrl+u/b by default) is the textarea's own readline key
// (kill line, back a character); it pages only when there is nothing to
// edit. pgup and pgdown always page.
func (m *model) keyPageUp(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.pageKeyPages(msg) {
		return nil, false
	}
	m.viewport.scrollUp(m.viewport.Height)
	return m.syncPinned(), true
}

func (m *model) keyPageDown(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.pageKeyPages(msg) {
		return nil, false
	}
	m.viewport.scrollDown(m.viewport.Height)
	return m.syncPinned(), true
}

// keyFind opens the find bar. A ctrl key (ctrl+f by default) does so
// only on an empty prompt, for the reason the page keys do.
func (m *model) keyFind(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.pageKeyPages(msg) {
		return nil, false
	}
	return m.openFind(""), true
}

func (m *model) pageKeyPages(msg tea.KeyMsg) bool {
	k := keyName(msg)
	return !strings.HasPrefix(k, "ctrl+") || m.input.Value() == ""
}

// keyEnter takes the completion if one is highlighted, then sends what
// is in the box: a command, a shell line, a queued prompt, or a turn.
func (m *model) keyEnter(tea.KeyMsg) (tea.Cmd, bool) {
	if c, idx := m.menu(); len(c) > 0 && !m.comp.args && !completed(m.input.Value(), c[idx].name) {
		m.completeAt(c[idx].guess)
		m.layout()
		m.refresh(false)
		if c[idx].args != "" || c[idx].guess || !strings.HasPrefix(c[idx].name, "/") {
			return nil, true // needs arguments or a path: let the user continue
		}
		m.input.SetValue(c[idx].name)
	}
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		return nil, true
	}
	// A "y" typed a moment after a permission prompt closed was meant
	// for the prompt, not for the model; sending it costs a turn of the
	// model guessing what "y" means.
	if len(text) == 1 && strings.ContainsAny(strings.ToLower(text), "ynar") && time.Since(m.pendingClosedAt) < strayKeyWindow {
		m.input.Reset()
		m.layout()
		m.status = "ignored a stray " + text + " meant for the approval prompt"
		m.refresh(false)
		return nil, true
	}
	if m.holdIfSecret(text, true, m.sendLine) {
		return nil, true
	}
	m.input.Reset()
	m.layout()
	return m.sendLine(text), true
}

// sendLine sends what was typed: a command, a shell line, a queued prompt,
// or a turn.
func (m *model) sendLine(text string) tea.Cmd {
	m.hist.remember(m.promptSafe(text))
	m.edits.reset() // undo must not bring a sent message, or its key, back
	if m.side != nil && !strings.HasPrefix(text, "/") {
		return m.askSide(text)
	}
	if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!") {
		m.typedByHand(text)
	}
	if m.turn.running && !strings.HasPrefix(text, "/") {
		// Queue it; finishTurn sends it once the model is done.
		m.turn.queued = append(m.turn.queued, text)
		m.status = joinKept(" · ", fmt.Sprintf("queued %d", len(m.turn.queued)), "sends when this turn ends",
			keyed(m.keys.First(keymap.Steer), "%s would have steered it into this turn instead"),
			keyed(m.keys.First(keymap.Cancel), "%s cancels the turn and restores it"),
			"/queue edits it")
		m.noteHint(func(s *hints.State) { s.Queued = true })
		m.refresh(false)
		return nil
	}
	switch {
	case strings.HasPrefix(text, "/"):
		return m.command(text)
	case strings.HasPrefix(text, "!"):
		return m.shell(strings.TrimSpace(text[1:]))
	}
	return m.submit(text)
}

// completed reports whether the input already says what the highlighted
// completion would make it: the whole command, or an @path typed out in
// full. Enter then sends rather than adding the space a tab would, which
// made "explain @README.md" take two presses to send.
func completed(v, name string) bool {
	if strings.TrimSpace(v) == name {
		return true
	}
	// An alias typed in full (/new for /clear) is already a command: the
	// fuzzy menu must not swap it for whatever happens to match first.
	if t := strings.TrimSpace(v); strings.HasPrefix(t, "/") && slash.Canonical(t) != t {
		return true
	}
	_, start, _, ok := prompt.MentionAtEnd(v)
	return ok && v[start:] == name
}

// setInput replaces what is being typed with a recalled line, leaving
// the cursor at its end and the box sized for it.
func (m *model) setInput(text string) {
	m.input.SetValue(text)
	m.input.CursorEnd()
	m.layout()
}

// quitArmWindow is how long a first ctrl+c when idle stays armed.
const quitArmWindow = 2 * time.Second

// strayKeyWindow is how long after a permission prompt closes a lone
// approval key is treated as meant for it.
const strayKeyWindow = 1500 * time.Millisecond

// clickTranscript toggles the entry drawn on the clicked row. It reports
// whether the click landed on one; anything else falls through to the
// viewport, which reads clicks as the start of a drag-scroll.
func (m *model) clickTranscript(y int) bool {
	// A dialog draws its own body where the transcript was: there is no
	// entry under the pointer, only one hidden behind the dialog.
	if !m.ready || m.mode().modal() {
		return false
	}
	// The header owns row 0 and the sticky plan the rows under it; the
	// viewport starts below both.
	row := y - 1 - m.planHeight()
	if row < 0 || row >= m.viewport.Height {
		return false
	}
	e := m.transcript.entryAtLine(m.viewport.YOffset + row)
	if e == nil {
		return false
	}
	e.expanded, e.final = !e.expanded, false
	m.click.folded = e
	if e.expanded {
		m.status = "expanded · click again to fold"
	} else {
		m.status = "folded"
	}
	m.refresh(false)
	return true
}
