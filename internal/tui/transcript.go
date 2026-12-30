package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/textfmt"
)

type entryKind int

const (
	entryInfo entryKind = iota
	entryCode           // verbatim lines: file views and diffs, coloured by prefix
	entryError
	entryUser
	entryAssistant
	entryThinking
	entryTool
	entryBanner
	entryVerdict // what the turn demonstrated, with its mark
	entryTip     // a one-time hint about a feature, fainter than the rest
	entryHelp    // the /help sheet: headings, commands and what they do
)

// The glyph on an information line is a small fixed vocabulary. A line
// that answers something you just typed carries none; a line that arrives
// on its own says in one glyph where it came from:
//
//	»  what the harness added to this request: skills, recalled memory,
//	   the repository map
//	⚑  something the harness noticed and you should know about
//	◆  the memory store changed
//	⚙  a background job
//	⇣  the context was compacted
//	↶  an undo or redo moved the tree or the conversation
//	◎  the session goal
//
// Two marks outside this vocabulary keep their own meaning: the ◆ in the
// header is the application's own mark, and the run of marks at the head
// of a tool line (⚙ queued, ▶ or the spinner running, ✓ done, ✗ failed,
// ⊘ denied) reports that call's state.
//
// Tips are the exception that carries no glyph: they are one-time hints
// about a feature, the least urgent line on the screen, and are rendered
// fainter than everything else.
const (
	noteAttached = "» "
	noteNotice   = "⚑ "
	noteMemory   = "◆ "
	noteJob      = "⚙ "
	noteCompact  = "⇣ "
	noteUndo     = "↶ "
	noteGoal     = "◎ "
	noteRetry    = "↻ "
)

type entry struct {
	kind entryKind
	text string // user text, assistant markdown, thinking, info/error text

	// tool fields
	call    agent.ToolCall
	input   strings.Builder // streamed partial JSON
	output  string
	isError bool
	done    bool
	running bool
	denied  bool
	dur     string
	started time.Time
	// ended is when the call finished, for the brief flash that says so,
	// and flashed is whether the last frame drew that flash — the frame
	// after it fades has to splice the ordinary mark back on.
	ended   time.Time
	flashed bool

	// live is the last lines of a command still running, liveRows the most
	// it has had (the block only grows, so the screen below stays put) and
	// liveSeq counts updates, for the render cache.
	live     []string
	liveRows int
	liveSeq  int

	// expanded shows this one entry in full, whatever the global
	// /verbose flag says. ctrl+o sets it on the last turn's entries and a
	// mouse click on a tool line sets it on that entry alone.
	expanded bool
	// livePreview is the diff computed while the call was still being
	// written, kept against the input it came from so it is computed once.
	livePreview, livePreviewFor string
	// liveWait is the ID of an earlier call of the same reply that edits
	// the same file and has not run yet: until it has, a preview of this
	// one would be a diff against content that is about to change.
	liveWait string
	// lineFrom and lineTo are the entry's line range in the last rendered
	// transcript, so a mouse click can be traced back to it.
	lineFrom, lineTo int
	// links are the URLs in the entry's own text, and linksFor the size
	// of the text they were read from: a renderer that breaks a long URL
	// across lines leaves only pieces of it on screen, and the hyperlink
	// on each piece has to point at the whole (see links.go).
	links    []string
	linksFor int

	// render cache
	rendered   string
	width      int
	final      bool // rendered from final content, safe to reuse
	renderedAt time.Time
	renderedN  int           // text length when rendered
	renderCost time.Duration // how long the last render took, for throttling
	verbose    bool          // rendered with expanded tool output
	foldAt     int           // the fold height (renderOpts.cap) it was rendered with
	form       int           // the banner's form it was rendered in (bannerForm)
	chunks     []mdChunk     // per-paragraph markdown cache
	// toolBody is the tool entry without the leading icon and without the
	// trailing elapsed on the first line. Spinner and elapsed are chrome:
	// they are applied each frame without rebuilding the body.
	lookedAt  string // what stands for the output of a call that only looked (see lookedAt)
	toolBody  string
	toolStamp string // last content fingerprint; chrome is not in it
}

// mdChunk caches the rendering of one markdown block.
type mdChunk struct {
	src, out string
	width    int
	// expanded is whether the block was rendered for a reader who asked
	// to see it in full: a mermaid diagram is drawn when it is folded and
	// shown as its source when it is expanded, so the cache has to know
	// which of the two it holds.
	expanded bool
	// partial marks a block whose fence was still open when it was
	// rendered. The text is the same once the fence closes — the renderer
	// closes it itself — so without this the finished block would be
	// served from the cache and never drawn.
	partial bool
}

// transcript is the ordered list of things shown in the viewport.
type transcript struct {
	entries  []*entry
	renderer *glamour.TermRenderer
	rWidth   int
	// codeRenderer draws fenced code blocks at codeWrap, a width wide
	// enough that glamour never word-wraps the code (see renderCodeBlock).
	codeRenderer *glamour.TermRenderer
	codeWrap     int
	// prevByTool is each tool's latest successful result among the
	// entries a render pass has drawn so far, nil outside a pass.
	prevByTool map[string]string
	// prevScanned counts the entries previousResult stepped over when it
	// had to scan, so a test can see a render pass never does.
	prevScanned int
	styleName   string // glamour standard style: "dark" or "light"
	styles      *styles
	// cwd shortens the absolute paths the agent writes into notices and
	// verdicts, the way tool lines already shorten theirs.
	cwd string
	// calm leaves out what a good ending would say twice (see calm.go);
	// plain mode shows every line.
	calm bool
	// lastRender is the size of the frame just built, so the next one can
	// size its builder in one allocation instead of growing into it.
	lastRender int
	// flashUntil is when the newest finished-call flash fades. One value
	// for the whole transcript: twenty calls returning together still
	// come to one deadline, and so to one timer.
	flashUntil time.Time
}

// liveRenderInterval throttles markdown rendering of streaming text.
const liveRenderInterval = 33 * time.Millisecond

func newTranscriptStyled(style string, sty *styles) *transcript {
	return &transcript{styleName: style, styles: sty}
}

// restyle switches the transcript to a new display mode ("dark"/"light")
// and styles, and drops every cached render so the next frame redraws every
// entry with the palette the theme just built. It keeps the entries themselves,
// so a live /theme switch recolours the whole conversation in place with no
// restart. Cheap: rendering is per-entry and the tail is what usually
// re-renders anyway.
func (t *transcript) restyle(style string, sty *styles) {
	t.styleName = style
	t.styles = sty
	t.renderer = nil
	t.rWidth = 0
	t.codeRenderer = nil
	t.codeWrap = 0
	for _, e := range t.entries {
		e.rendered = ""
		e.width = 0
		e.final = false
		// The per-block markdown cache is keyed by source, width and
		// fold state — nothing that a theme switch changes — so leaving
		// it in place served every assistant message back in the old
		// palette's escape codes, however many times the frame was
		// rebuilt. Same for the cached tool body.
		e.chunks = nil
		e.toolBody, e.toolStamp = "", ""
	}
	t.lastRender = 0
}

func (t *transcript) add(e *entry) *entry {
	t.entries = append(t.entries, e)
	return e
}

func (t *transcript) info(s string)   { t.add(&entry{kind: entryInfo, text: s}) }
func (t *transcript) tip(s string)    { t.add(&entry{kind: entryTip, text: s}) }
func (t *transcript) help(s string)   { t.add(&entry{kind: entryHelp, text: s}) }
func (t *transcript) code(s string)   { t.add(&entry{kind: entryCode, text: s}) }
func (t *transcript) banner(s string) { t.add(&entry{kind: entryBanner, text: s}) }
func (t *transcript) user(s string)   { t.add(&entry{kind: entryUser, text: s}) }

func (t *transcript) errorf(f string, a ...any) {
	t.add(&entry{kind: entryError, text: fmt.Sprintf(f, a...)})
}

// last returns the trailing entry if it has the given kind and is still
// open. Notes printed since do not end it: a command refused while the model
// was writing cut its sentence in two, the rest of the word below the note.
func (t *transcript) last(kind entryKind) *entry {
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := t.entries[i]
		if e.kind == kind && !e.done {
			return e
		}
		if !isNote(e.kind) {
			break
		}
	}
	return nil
}

// isNote reports whether an entry is the interface talking.
func isNote(k entryKind) bool {
	switch k {
	case entryInfo, entryError, entryTip, entryHelp, entryCode:
		return true
	}
	return false
}

// namesItsCall reports whether a tool event carries the call it is
// about. Every one the agent emits does, and the transcript has nothing
// to attach one to otherwise — but dereferencing a missing call would
// take the whole window down over a malformed event, which is a poor
// trade for a line that could simply not be drawn.
func namesItsCall(ev agent.Event) bool {
	switch ev.Kind {
	case agent.EvToolStart, agent.EvToolRun, agent.EvToolResult, agent.EvToolOutput:
		return ev.Call != nil
	}
	return true
}

func (t *transcript) apply(ev agent.Event) {
	if !namesItsCall(ev) {
		return
	}
	switch ev.Kind {
	case agent.EvText:
		e := t.last(entryAssistant)
		if e == nil {
			e = t.add(&entry{kind: entryAssistant})
		}
		e.text += ev.Text
	case agent.EvThinking:
		e := t.last(entryThinking)
		if n := len(t.entries); e == nil && n > 0 && t.entries[n-1].kind == entryThinking && strings.TrimSpace(t.entries[n-1].text) != "" {
			// A thought straight after a finished thought is the same
			// thought going on: one block, not a stack of them.
			e = t.entries[n-1]
			e.done = false
			e.text = strings.TrimRight(e.text, "\n") + "\n\n"
		}
		if e == nil {
			e = t.add(&entry{kind: entryThinking, started: time.Now()})
		}
		e.text += ev.Text
	case agent.EvToolStart:
		t.closeOpen()
		t.add(&entry{kind: entryTool, call: *ev.Call})
	case agent.EvToolInput:
		if e := t.lastTool(ev.Call); e != nil {
			e.input.WriteString(ev.Text)
		}
	case agent.EvToolRun:
		e := t.findTool(ev.Call.ID)
		if e == nil {
			t.closeOpen()
			e = t.add(&entry{kind: entryTool})
		}
		e.call = *ev.Call
		e.takeInput(ev.Call.Input)
		e.running = true
		e.started = time.Now()
	case agent.EvToolOutput:
		if e := t.findTool(ev.Call.ID); e != nil && e.running {
			e.setLive(ev.Text)
		}
	case agent.EvToolResult:
		if ev.Call != nil && ev.Call.Name == "goal_status" && !ev.IsError {
			// The goal's end is the one line the user is waiting for; a
			// tool result in faint text is not where they look for it.
			t.closeOpen()
			t.add(&entry{kind: entryVerdict, text: noteGoal + present.GoalEnded(ev.Output)})
		}
		e := t.findTool(ev.Call.ID)
		if e == nil {
			e = t.add(&entry{kind: entryTool, call: *ev.Call})
		}
		e.call = *ev.Call
		e.running = false
		e.live, e.liveRows = nil, 0
		e.done = true
		e.ended = time.Now()
		t.flashUntil = e.ended.Add(flashFor)
		end := present.EndOf(e.call.Name, string(e.call.Input), ev.Output, ev.IsError, ev.Duration)
		e.output, e.isError, e.dur = end.Output, end.Failed, end.Label
		// A later edit of the same file was waiting for this one to run
		// before showing its preview; nothing of its own has changed, so
		// its cached render has to be dropped for it to be drawn again.
		for _, w := range t.entries {
			if w.kind == entryTool && w.liveWait == e.call.ID {
				w.rendered = ""
			}
		}
	case agent.EvDiscard:
		t.dropOpen()
	case agent.EvTextBlockDone:
		t.closeOpen()
	case agent.EvTurnDone:
		t.closeOpen()
	case agent.EvCompacted:
		t.closeOpen()
		t.info(noteCompact + present.Compacted(ev.Text))
	case agent.EvVerdict:
		// The one line that says whether the turn showed its work. It was
		// dropped here for a long time while headless mode printed it.
		t.closeOpen()
		t.add(&entry{kind: entryVerdict, text: present.Verdict(t.cwd, ev.Text), isError: ev.IsError})
		// What the checks themselves say, on the same evidence model as
		// /status, the web UI and the headless result.
		if line, ok := present.Evidence(t.cwd, ev.Evidence); ok && !(t.calm && addsNothing(ev)) {
			t.add(&entry{kind: entryVerdict, text: line, isError: ev.Evidence.Blocks})
		}
	case agent.EvRetry:
		// The status line that counted the retry down is gone the moment
		// the call lands, so a turn that cost four attempts read exactly
		// like one that cost none. One dim line under the turn says so.
		t.closeOpen()
		t.info(noteRetry + ev.Text)
	case agent.EvNotice:
		if present.Routine(ev.Text) || t.calm && t.takesBack(ev.Text) {
			return
		}
		t.closeOpen()
		if isAttachNote(ev.Text) {
			t.info(noteAttached + present.Notice(t.cwd, ev.Text))
		} else {
			t.info(noteNotice + present.Notice(t.cwd, ev.Text))
		}
	}
}

func (t *transcript) lastTool(call *agent.ToolCall) *entry {
	if call == nil {
		for i := len(t.entries) - 1; i >= 0; i-- {
			if e := t.entries[i]; e.kind == entryTool && !e.done {
				return e
			}
		}
		return nil
	}
	return t.findTool(call.ID)
}

func (t *transcript) findTool(id string) *entry {
	for i := len(t.entries) - 1; i >= 0; i-- {
		if e := t.entries[i]; e.kind == entryTool && e.call.ID == id {
			return e
		}
	}
	return nil
}

// dropOpen throws away the text and thinking still streaming: the call
// that produced them failed and is being retried elsewhere, so half an
// answer followed by a whole one would read as two.
func (t *transcript) dropOpen() {
	for len(t.entries) > 0 {
		e := t.entries[len(t.entries)-1]
		if (e.kind == entryAssistant || e.kind == entryThinking) && !e.done {
			t.entries = t.entries[:len(t.entries)-1]
			continue
		}
		return
	}
}

// closeOpen marks streaming text/thinking entries finished so the next delta
// starts a new entry and the finished one gets rendered as final markdown.
func (t *transcript) closeOpen() {
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := t.entries[i]
		if e.kind == entryThinking && !e.done && strings.TrimSpace(e.text) == "" {
			t.entries = append(t.entries[:i], t.entries[i+1:]...)
			continue
		}
		if e.kind == entryAssistant && !e.done && textfmt.PunctuationOnly(e.text) {
			// Some models emit a bare "." between tool calls; a lone dot
			// in the transcript reads as a broken answer.
			t.entries = append(t.entries[:i], t.entries[i+1:]...)
			continue
		}
		if e.kind == entryAssistant || e.kind == entryThinking {
			if !e.done {
				e.done = true
				e.final = false
				e.ended = time.Now()
			}
			continue
		}
		if e.kind == entryTool || isNote(e.kind) {
			continue
		}
		break
	}
}

func (t *transcript) finishTurn() { t.closeOpen() }

// dropEmptyTrailing removes a streaming assistant entry that never got text
// (e.g. a cancelled turn) so no blank block lingers.
func (t *transcript) dropEmptyTrailing() {
	if n := len(t.entries); n > 0 {
		e := t.entries[n-1]
		if e.kind != entryAssistant {
			return
		}
		// A reply cut off mid-stream can end on the start of a line
		// that never arrived: a bare "###" or "- " rendered as an empty
		// heading or bullet under the "cancelled" line.
		e.text = strings.TrimRight(e.text, " \t\n")
		for {
			i := strings.LastIndexByte(e.text, '\n')
			if strings.Trim(e.text[i+1:], "#*->_ \t") != "" {
				break
			}
			e.text = strings.TrimRight(e.text[:max(i, 0)], " \t\n")
			if i < 0 {
				break
			}
		}
		if strings.TrimSpace(e.text) == "" {
			t.entries = t.entries[:n-1]
		} else {
			e.rendered, e.final = "", false
		}
	}
}

func (t *transcript) permissionAnswered(call agent.ToolCall, d agent.Decision) {
	if e := t.findTool(call.ID); e != nil && d == agent.Deny {
		e.denied = true
	}
}

// loadHistory renders a resumed conversation.
func (t *transcript) loadHistory(msgs []llm.Message) {
	results := map[string]llm.Block{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult {
				results[b.ToolUseID] = b
			}
		}
	}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch {
			case m.Role == llm.RoleUser && b.Type == llm.BlockText:
				t.historyUser(b)
			case b.Type == llm.BlockText:
				t.add(&entry{kind: entryAssistant, text: b.Text, done: true})
			case b.Type == llm.BlockToolUse:
				e := &entry{kind: entryTool, call: agent.ToolCall{ID: b.ID, Name: b.Name, Input: b.Input}, done: true}
				e.input.Write(b.Input)
				r, ok := results[b.ID]
				if !ok {
					// Only terminal states are replayed. A call with no
					// result never reached one — the session ended first
					// — and must not come back wearing a tick.
					e.isError, e.output = true, "no result recorded: the session ended before this call returned"
					t.add(e)
					continue
				}
				// A reopened session reads its rows the way the live
				// ones did: a failing test run keeps its ✗, a missing
				// file is still an answer.
				end := present.EndOf(b.Name, string(b.Input), r.Text, r.IsError, 0)
				e.output, e.isError = end.Output, end.Failed
				t.add(e)
			}
		}
	}
}

// --- rendering ---

// abortUnfinished closes tool entries that never got a result, so a turn
// that ended in a provider error does not leave a spinner turning against
// a call that will never come back. It reports how many it closed.
func (t *transcript) abortUnfinished(reason string) int {
	n := 0
	for _, e := range t.entries {
		if e.kind == entryTool && !e.done {
			e.running, e.done, e.isError, e.final = false, true, true, false
			if strings.TrimSpace(e.output) == "" {
				e.output = reason
			}
			n++
		}
	}
	return n
}

// toggleLastTurn expands the entries of the most recent turn, or collapses
// them when they are already expanded. Only the last turn: reopening the
// whole transcript is what /verbose is for, and kimi's rule — recent turns
// only — keeps the jump on screen. It reports what it did.
func (t *transcript) toggleLastTurn() (expanded, any bool) {
	start := 0
	for i := len(t.entries) - 1; i >= 0; i-- {
		if t.entries[i].kind == entryUser {
			start = i
			break
		}
	}
	all := true
	for _, e := range t.entries[start:] {
		if e.expandable() {
			any = true
			if !e.expanded {
				all = false
			}
		}
	}
	if !any {
		return false, false
	}
	for _, e := range t.entries[start:] {
		if e.expandable() {
			e.expanded = !all
			e.final = false
		}
	}
	return !all, true
}

// entryAtLine finds the expandable entry drawn on a line of the rendered
// transcript, for a mouse click.
func (t *transcript) entryAtLine(line int) *entry {
	for _, e := range t.entries {
		if line >= e.lineFrom && line <= e.lineTo && e.expandable() {
			return e
		}
	}
	return nil
}

// entryAt finds the entry drawn on a line of the rendered transcript,
// expandable or not, nil on a separator line between two.
func (t *transcript) entryAt(line int) *entry {
	for _, e := range t.entries {
		if line >= e.lineFrom && line <= e.lineTo {
			return e
		}
	}
	return nil
}

// previousResult is the last result of the same tool before e, or "".
// Inside a render pass it is the pass's running record (see render);
// outside one — a single entry drawn on its own — the transcript is
// scanned.
func (t *transcript) previousResult(e *entry) string {
	if t.prevByTool != nil {
		return t.prevByTool[e.call.Name]
	}
	for i := len(t.entries) - 1; i >= 0; i-- {
		t.prevScanned++
		if t.entries[i] != e {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			t.prevScanned++
			p := t.entries[j]
			if p.kind == entryTool && p.call.Name == e.call.Name && p.done && !p.isError {
				return strings.TrimRight(p.output, "\n")
			}
		}
		return ""
	}
	return ""
}

// expandable reports whether showing this entry in full would say more
// than the folded form does.
func (e *entry) expandable() bool {
	switch e.kind {
	case entryTool:
		return e.output != "" || e.call.Preview != "" || e.input.Len() > 0
	case entryThinking:
		return e.done && strings.TrimSpace(e.text) != ""
	case entryAssistant:
		// A message is expandable when something in it was drawn rather
		// than shown: ctrl+o swaps the diagram for its mermaid source.
		return e.done && strings.Contains(e.text, "```mermaid")
	}
	return false
}

// thoughtFor is how long the model spent on a finished thought, or zero
// when the entry did not record it (a resumed conversation).
func (e *entry) thoughtFor() time.Duration {
	if e.started.IsZero() || e.ended.IsZero() || !e.ended.After(e.started) {
		return 0
	}
	return e.ended.Sub(e.started)
}

// takeInput makes input what the entry shows as the call's arguments, in
// place of what the model streamed: a hook, or the agent's own repair of a
// path, may have changed them since, and what is asked about and run is
// the changed call.
func (e *entry) takeInput(input []byte) {
	if len(input) == 0 || e.inputJSON() == string(input) {
		return
	}
	e.input.Reset()
	e.input.Write(input)
	e.rendered, e.final = "", false
}

func (e *entry) inputJSON() string {
	if e.input.Len() > 0 {
		return e.input.String()
	}
	return string(e.call.Input)
}
