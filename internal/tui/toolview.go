package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// How one tool call is drawn: the chrome around it (the state glyph, the
// elapsed time, the fold marks), the body — arguments while they stream,
// a preview while it waits for approval, output once it has run — and the
// clipping that keeps a thousand-line result to a few lines until ctrl+o
// asks for the rest.

// toolStamp fingerprints a tool entry's content. Spinner and live elapsed
// are chrome and are not in it, so a tick does not rebuild the body.
func toolStamp(e *entry, o renderOpts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d %d %t %t %t %t %q %s",
		e.input.Len(), len(e.output), e.running, e.done, e.denied, e.isError, e.dur, e.call.Name)
	if o.pending != nil && o.pending.call.ID == e.call.ID {
		fmt.Fprintf(&b, " p%d", len(o.pending.call.Preview))
		if o.expand(e) {
			b.WriteByte('x')
		}
	}
	if o.pending != nil && o.pending.call.ID != e.call.ID {
		// Another call holds the approval prompt; this one is drawn as
		// waiting for it.
		b.WriteString(" aw")
	}
	if e.livePreviewFor != "" {
		b.WriteByte(' ')
		b.WriteString(e.livePreviewFor)
	}
	if e.liveWait != "" {
		b.WriteString(" w" + e.liveWait)
	}
	if e.liveSeq > 0 {
		fmt.Fprintf(&b, " o%d", e.liveSeq)
	}
	return b.String()
}

func toolIcon(sty *styles, e *entry, o renderOpts) string {
	icon := sty.tool.Render("⚙")
	switch {
	case e.denied:
		icon = sty.err.Render("⊘")
	case e.done && e.isError:
		icon = sty.err.Render("✗")
	case flashing(sty, e, o.at()):
		// A call that has just finished flashes for a moment, so a glance
		// away and back still says which line moved.
		icon = sty.accent.Bold(true).Render("✓")
	case e.done:
		icon = sty.ok.Render("✓")
	case e.running && o.spinner != "":
		icon = sty.accent.Render(o.spinner)
	case e.running:
		icon = sty.accent.Render("▶")
	}
	return icon
}

func toolElapsed(sty *styles, e *entry, o renderOpts) string {
	switch {
	case e.dur != "" && flashing(sty, e, o.at()):
		// Bright for the same moment the mark is: the two are one flash,
		// and the text is the same text, so nothing moves.
		return sty.accent.Render(" " + e.dur)
	case e.dur != "":
		return sty.faint.Render(" " + e.dur)
	case e.running && !e.started.IsZero():
		if el := time.Since(e.started); el > time.Second {
			return sty.faint.Render(" " + textfmt.Duration(el))
		}
	}
	return ""
}

// A tool block has a thin coloured edge down its left, so calls can be
// found by eye in a long transcript. The ✓/✗ sign stays: colour alone is
// not enough.
const (
	edgeGlyph = "▎"
	edgeCols  = 2 // the edge and the space after it
)

// toolWidth is the columns a tool block's text has inside width.
func toolWidth(width int, o renderOpts) int {
	if o.plain {
		return width
	}
	return width - edgeCols
}

// toolChrome puts what changes between frames onto a cached tool body: the
// icon, the time, and the edge in the colour of the call's state.
func (t *transcript) toolChrome(e *entry, width int, o renderOpts) string {
	sty := t.styles
	first, rest, found := strings.Cut(e.toolBody, "\n")
	line := toolIcon(sty, e, o) + " " + first
	if o.plain {
		line += toolElapsed(sty, e, o)
	} else if right := toolRight(sty, e, o); right != "" {
		// One column short of the edge, so it does not run into the
		// window's side or the scrollbar.
		room := toolWidth(width, o) - ansi.StringWidth(right) - 1
		if ansi.StringWidth(line) >= room {
			line = ansi.Truncate(line, max(room-1, 0), "…")
		}
		line += strings.Repeat(" ", max(room-ansi.StringWidth(line), 1)) + right
	}
	if found {
		line += "\n" + rest
	}
	if o.plain {
		return line
	}
	line = onLines(sty.surf.block, line, toolWidth(width, o))
	edge := on(sty.surf.block, edgeStyle(sty, e, o).Render(edgeGlyph)+" ", edgeCols)
	return edge + strings.ReplaceAll(line, "\n", "\n"+edge)
}

// toolRight is what a tool line ends with: how long it took, and in words
// when it did not go well.
func toolRight(sty *styles, e *entry, o renderOpts) string {
	took := strings.TrimPrefix(ansi.Strip(toolElapsed(sty, e, o)), " ")
	if e.lookedAt != "" {
		took = strings.TrimSuffix(e.lookedAt+" · "+took, " · ")
	}
	word, style := "", sty.faint
	switch {
	case e.denied:
		word, style = i18n.T("denied"), sty.warn
	case e.done && e.isError:
		word, style = i18n.T("failed"), sty.err
	case flashing(sty, e, o.at()):
		style = sty.accent
	}
	switch {
	case word == "" && took == "":
		return ""
	case word == "":
		return style.Render(took)
	case took == "":
		return style.Render(word)
	}
	return style.Render(word) + sty.faint.Render(" · "+took)
}

// sedPrint is sed used to print lines by number. The approval rules do not
// count any sed as a safe read, as it can write and run commands; for how a
// finished call is drawn, a script of only numbers and p is one.
var sedPrint = regexp.MustCompile(`\bsed -n (?:'[\d,$;p ]+'|"[\d,;p ]+"|[\d,]+p) `)

// cdFirst is the "cd dir &&" a command starts with, which the approval rules
// do not count as a read either.
var cdFirst = regexp.MustCompile(`^\s*cd [^;&|<>$` + "`" + `\n]+&& *`)

// failedLines is how much of a failure shows before ctrl+o: enough for the
// error itself, not for the build that led up to it.
const failedLines = 8

// lookedAt is how much a call that only looked at something found, "84
// lines", or "" for a call whose output is worth showing: it changed or ran
// something, it failed, or it said so little that a count would say less.
func lookedAt(e *entry, body string) string {
	if e.isError || e.denied {
		return ""
	}
	switch e.call.Name {
	case "read_file":
		// "6 of 42 lines", when it was a part of the file.
		if s := tool.ReadSummary(body, ""); s != "" {
			return s[strings.LastIndex(s, ": ")+1+len(" "):]
		}
	case "grep", "glob", "list_dir":
	case "todo":
		// The plan itself stands above the transcript.
		if tally := body[strings.LastIndexByte(body, '\n')+1:]; strings.HasSuffix(tally, " done") {
			return tally
		}
		return ""
	case "bash":
		cmd := cdFirst.ReplaceAllString(shell.CommandOf(e.inputJSON()), "")
		if !shell.SafeRead(sedPrint.ReplaceAllString(cmd, "cat ")) {
			return ""
		}
	default:
		return ""
	}
	n := 0
	for _, l := range strings.Split(body, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	if n <= 2 && e.call.Name != "read_file" {
		return ""
	}
	if textfmt.Truncated(body) {
		return fmt.Sprintf("over %d lines", n-1) // less the mark of the gap
	}
	return textfmt.Plural(n, "line")
}

func edgeStyle(sty *styles, e *entry, o renderOpts) lipgloss.Style {
	switch {
	case e.denied:
		return sty.warn
	case e.done && e.isError:
		return sty.err
	case e.done:
		return sty.ok
	case e.running:
		return sty.accent
	}
	return sty.faint
}

func (t *transcript) renderTool(e *entry, width int, o renderOpts) string {
	full := width
	width = toolWidth(width, o)
	var sb strings.Builder
	name := t.styles.tool.Bold(true).Render(e.call.Name)
	summary := present.ToolSummary(e.call.Name, e.inputJSON(), summaryRoom(e.call.Name, width), o.cwd)
	if o.renderer != nil {
		if r, ok := o.renderer(e.call.Name); ok {
			if lines := r.RenderCall(json.RawMessage(e.inputJSON()), tool.RenderContext{Expanded: o.expand(e)}); len(lines) > 0 {
				summary = truncateLine(textfmt.Reveal(strings.Join(lines, " · ")), summaryRoom(e.call.Name, width))
			}
		}
	}
	pendingHere := o.pending != nil && o.pending.call.ID == e.call.ID
	if !e.done && !e.running && !pendingHere && e.input.Len() > 0 {
		// The model is still streaming the call's input. For a file write
		// that can be a minute of silence otherwise; say what is being
		// written and how much has arrived.
		if o.pending != nil && json.Valid([]byte(e.inputJSON())) {
			// The input is all here and another call's prompt is open:
			// this one is queued behind it (parallel calls are approved
			// one at a time), and "so far" would stay stale until then.
			summary += " · waiting for approval"
		} else if s := streamingSummary(e.call.Name, e.input.String(), o.cwd); s != "" {
			summary = textfmt.Reveal(s)
		}
	}
	sb.WriteString(name + " " + t.styles.dim.Render(summary))
	if present.PrivateShell(e.call.ID) {
		sb.WriteString(t.styles.faint.Render(" · " + present.NotShared))
	}
	if !e.done && !e.running && !pendingHere && o.preview != nil && liveEdit(e.call.Name) {
		// The arguments are complete but the call has not run: show what
		// it would do now, while the model is still writing the rest of
		// the turn, rather than after the fact.
		raw := e.inputJSON()
		e.liveWait = ""
		if json.Valid([]byte(raw)) {
			if by := t.earlierEditOfSameFile(e, []byte(raw), o); by != nil {
				// Its preview would be a diff against the file before the
				// earlier edit, which the model wrote this one after.
				e.liveWait = by.call.ID
				e.livePreview, e.livePreviewFor = "", ""
				sb.WriteString("\n" + t.styles.faint.Render("  preview shown once the earlier edit of this file runs"))
			}
		}
		if e.liveWait == "" && json.Valid([]byte(raw)) {
			if e.livePreviewFor != raw {
				e.livePreview, e.livePreviewFor = o.preview(e.call.Name, []byte(raw)), raw
			}
			if e.livePreview != "" {
				sb.WriteString("\n" + renderPreview(t.styles, e.livePreview, width, o.lines(12), !o.expand(e)))
			}
		}
	}
	if o.pending != nil && o.pending.call.ID == e.call.ID {
		previewMax, inputMax := pendingPreviewLines, pendingInputLines
		if o.expand(e) {
			previewMax, inputMax = showWhole, showWhole
		}
		if o.pending.call.Preview != "" {
			sb.WriteString("\n" + renderPreview(t.styles, o.pending.call.Preview, width, previewMax, !o.expand(e)))
			// Said here as the key line has no room for it in most
			// windows. A preview clipped by lines already says it.
			if !o.expand(e) && !pendingExpandable(o.pending.call) && previewCut(o.pending.call.Preview, width) {
				sb.WriteString("\n" + t.styles.faint.Render("  … long lines are cut, ctrl+o to expand"))
			}
		}
		text := ""
		switch {
		case e.call.Name == "bash":
			text = strings.Join(commandRows(o.pending.call, width, o.cwd), "\n")
		case o.pending.call.Preview == "":
			text = textfmt.Reveal(prettyInputFor(e.call.Name, e.inputJSON(), o.expand(e)))
		}
		if text != "" {
			sb.WriteString("\n" + t.styles.dim.Render(indent(clipTool(text, inputMax, !o.expand(e)), "  ")))
		}
		return t.finishTool(e, sb.String(), full, o)
	}
	if e.running && !e.done && e.liveRows > 0 {
		for _, l := range liveBlock(e, width, o) {
			sb.WriteString("\n" + t.styles.faint.Render(l))
		}
	}
	if e.done && !e.isError && e.call.Preview != "" && !e.denied {
		max := o.lines(12)
		if o.expand(e) {
			max = 200
		}
		sb.WriteString("\n" + renderPreview(t.styles, e.call.Preview, width, max, !o.expand(e)))
	}
	if e.done && e.output != "" {
		max := o.lines(8)
		if o.expand(e) {
			max = expandedLines
		}
		body, diag := splitDiagnostics(strings.TrimRight(displayText(e.output), "\n"))
		out := ""
		e.lookedAt = ""
		if !o.plain && !o.expand(e) {
			e.lookedAt = lookedAt(e, body)
		}
		switch lines := t.toolLines(e, body, o, max); {
		case e.lookedAt != "":
			// The row says how much there was; ctrl+o or a click shows it.
		case e.isError:
			// A failed build says what went wrong at the end. Keeping the
			// head kept the compiler's preamble and dropped the error.
			if !o.expand(e) {
				max = min(max, failedLines)
			}
			out = tailLines(body, max)
		case lines != nil:
			// The tool said how its result reads (see tool.Renderer).
			out = clipTool(strings.Join(lines, "\n"), max, !o.expand(e))
		default:
			out = clipTool(body, max, !o.expand(e))
		}
		style := t.styles.faint
		if e.isError {
			style = t.styles.err
		}
		if out != "" {
			sb.WriteString("\n" + style.Render(indent(lipgloss.NewStyle().Width(width-4).Render(out), "  ")))
		}
		if diag != "" {
			// Language-server problems after an edit are never clipped
			// and never faint: they are the thing to read next.
			sb.WriteString("\n" + t.styles.err.Render(indent(lipgloss.NewStyle().Width(width-4).Render(clipNote(diag, 12, false)), "  ")))
		}
	}
	return t.finishTool(e, sb.String(), full, o)
}

// liveEdit reports whether a tool's call is previewed while it streams.
func liveEdit(name string) bool {
	return name == "edit_file" || name == "write_file" || name == "notebook_edit"
}

// earlierEditOfSameFile finds an earlier call of e's reply that edits a
// file e edits and has not finished running, or nil. The reply is what
// follows the last line the user typed.
func (t *transcript) earlierEditOfSameFile(e *entry, input []byte, o renderOpts) *entry {
	at := -1
	for i := len(t.entries) - 1; i >= 0; i-- {
		if t.entries[i] == e {
			at = i
			break
		}
	}
	if at < 0 {
		return nil
	}
	var mine []string
	for i := at - 1; i >= 0; i-- {
		p := t.entries[i]
		if p.kind == entryUser {
			return nil
		}
		if p.kind != entryTool || p.done || !liveEdit(p.call.Name) {
			continue
		}
		if mine == nil {
			if mine = touchedFiles(o, e.call.Name, input); len(mine) == 0 {
				return nil
			}
		}
		for _, f := range touchedFiles(o, p.call.Name, []byte(p.inputJSON())) {
			for _, g := range mine {
				if f == g {
					return p
				}
			}
		}
	}
	return nil
}

// touchedFiles is the files a call edits, as the tool resolves them, or
// the cleaned "path" argument when there is no tool to ask.
func touchedFiles(o renderOpts, name string, input []byte) []string {
	if o.touches != nil {
		return o.touches(name, input)
	}
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(input, &in) != nil || in.Path == "" {
		return nil
	}
	return []string{filepath.Clean(in.Path)}
}

func (t *transcript) finishTool(e *entry, body string, width int, o renderOpts) string {
	// The body is fitted here, not only once the chrome is on: a frame
	// that splices a new spinner onto the cached body (see render) never
	// passes through the fitting again.
	e.toolBody = fitWidth(body, toolWidth(width, o))
	return t.toolChrome(e, width, o)
}

// streamingSummary is tool.StreamingSummary with the transcript's path
// shortening (relative under cwd, ~ for home).
func streamingSummary(name, partial, cwd string) string {
	return tool.StreamingSummary(name, partial, func(p string) string { return relTo(cwd, p) })
}

// isAttachNote reports a notice about what the harness attached to the
// request: skills, recalled memory, the repository map.
func isAttachNote(text string) bool {
	for _, p := range []string{"skills attached", "memory recalled", "repository map attached", "sent the model the whole project"} {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// splitDiagnostics separates a tool result from the language-server
// diagnostics appended to it, so problems can be shown on their own.
func splitDiagnostics(out string) (body, diag string) {
	i := strings.Index(out, "[diagnostics]\n")
	if i < 0 {
		return out, ""
	}
	return strings.TrimRight(out[:i], "\n"), "✗ " + strings.TrimSpace(strings.TrimPrefix(out[i:], "[diagnostics]\n"))
}

// flashFor is how long a finished tool line stays bright.
const flashFor = 400 * time.Millisecond

// flashing reports whether this call finished recently enough to be drawn
// brightly. It is a pure read of when the result arrived, so however many
// calls finish together they all flash from the same frame and fade in the
// same one — the model arms a single timer for the lot (see
// model.scheduleFlash).
//
// There is no flash at all on a terminal that has only the sixteen ANSI
// colours: the bright form would be the ordinary form, so it would say
// nothing, and there is nothing to schedule. A failed or denied call is
// not flashed either — its own mark already says what happened, and a
// celebration of a failure reads wrong.
func flashing(sty *styles, e *entry, now time.Time) bool {
	return !sty.ansiOnly && e.done && !e.isError && !e.denied &&
		!e.ended.IsZero() && now.Sub(e.ended) < flashFor
}

// How much of a call awaiting approval is shown before ctrl+o expands it.
const (
	pendingPreviewLines = 60
	pendingInputLines   = 30
	// showWhole is the line limit of an expanded call that is waiting for
	// its answer: none. What is approved can be read to its end.
	showWhole = math.MaxInt - clipSlack
)

// commandRows is what a bash call's tool line leaves out, laid out for its
// approval prompt one row per screen line: the whole command when the line
// cut it at the width, and the text it is given on stdin, which for a
// command like "bash" is the script that runs. nil when the line says it
// all.
func commandRows(c agent.ToolCall, width int, cwd string) []string {
	if c.Name != "bash" {
		return nil
	}
	var in struct {
		Command string `json:"command"`
		Stdin   string `json:"stdin"`
	}
	if json.Unmarshal(c.Input, &in) != nil {
		return nil
	}
	var rows []string
	add := func(s string) {
		s = strings.ReplaceAll(textfmt.Reveal(strings.TrimRight(s, "\n")), "\t", tabStop)
		rows = append(rows, strings.Split(ansi.Hardwrap(s, max(width-4, 1), true), "\n")...)
	}
	raw := string(c.Input)
	if present.ToolSummary(c.Name, raw, summaryRoom(c.Name, width), cwd) != present.ToolSummary(c.Name, raw, showWhole, cwd) {
		add(in.Command)
	}
	if in.Stdin != "" {
		add("stdin:")
		add(in.Stdin)
	}
	return rows
}

// summaryRoom is how many columns a tool line has for the call's summary.
func summaryRoom(name string, width int) int { return width - len(name) - 14 }

// pendingClipped reports whether the prompt on screen shows less of the
// call than ctrl+o would.
func (m *model) pendingClipped(c agent.ToolCall) bool {
	width := toolWidth(m.contentWidth(), renderOpts{plain: m.opts.Plain})
	return pendingExpandable(c) || previewCut(c.Preview, width) ||
		len(commandRows(c, width, m.opts.Cwd)) >= pendingInputLines+clipSlack
}

// previewCut reports whether renderPreview cuts a line of preview at width.
func previewCut(preview string, width int) bool {
	if preview == "" {
		return false
	}
	preview = strings.ReplaceAll(textfmt.Reveal(preview), "\t", tabStop)
	hunks, ok := parseUnifiedDiff(preview)
	if !ok {
		for _, l := range previewBody(preview) {
			if ansi.StringWidth(l) > width-4 {
				return true
			}
		}
		return false
	}
	room := diffTextWidth(width, diffGutter(hunks))
	for _, h := range hunks {
		for _, l := range h.trimContext().lines {
			if ansi.StringWidth(l.text) > room {
				return true
			}
		}
	}
	return false
}

// pendingExpandable reports whether ctrl+o would actually show more of a
// call awaiting approval, so the key line can offer it only when it would
// do something. A bash command depends on the width: see pendingClipped.
func pendingExpandable(c agent.ToolCall) bool {
	if c.Preview != "" {
		return previewLines(c.Preview) >= pendingPreviewLines+clipSlack
	}
	if c.Name == "bash" {
		return false
	}
	if full := prettyInput(string(c.Input)); full != "" {
		return len(strings.Split(full, "\n")) >= pendingInputLines+clipSlack
	}
	return false
}

// previewLines counts the lines renderPreview would draw for a preview.
func previewLines(preview string) int {
	return len(previewBody(preview))
}

// previewBody is a preview's lines without the file header: only the
// "---"/"+++" lines before the first hunk are the header, so a removed
// line whose text starts with "-- " is content, not a header.
func previewBody(preview string) []string {
	var lines []string
	inHunk := false
	for _, l := range strings.Split(strings.TrimRight(preview, "\n"), "\n") {
		if strings.HasPrefix(l, "@@") {
			inHunk = true
		}
		if !inHunk && (strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ")) {
			continue // the file name is already on the tool line
		}
		lines = append(lines, l)
	}
	return lines
}

// renderPreview draws a unified diff with line numbers, elided gaps and
// word-level highlighting (see diff.go), or shows plain preview text as
// it is when the preview is not a diff. A preview carries the file's own
// bytes, and it is what the call is approved by, so its control characters
// are written out rather than obeyed: a \r inside a line would otherwise
// hide everything before it. The \r that ends a CRLF line is dropped.
func renderPreview(sty *styles, preview string, width, maxLines int, expandable bool) string {
	preview = textfmt.Reveal(preview)
	if hunks, ok := parseUnifiedDiff(preview); ok {
		return renderDiff(sty, hunks, width, maxLines, expandable)
	}
	lines := previewBody(preview)
	hidden := 0
	if len(lines) >= maxLines+clipSlack {
		hidden, lines = len(lines)-maxLines, lines[:maxLines]
	}
	out := make([]string, 0, len(lines)+1)
	for _, l := range lines {
		// Column-aware: a byte slice here cut multi-byte runes in half and
		// printed the halves as replacement characters.
		if maxLines != showWhole {
			l = fitLine(l, width-4)
		}
		switch {
		case strings.HasPrefix(l, "+"):
			out = append(out, "  "+sty.diffAdd.Render(l))
		case strings.HasPrefix(l, "-"):
			out = append(out, "  "+sty.diffDel.Render(l))
		case strings.HasPrefix(l, "@@"):
			out = append(out, "  "+sty.accent.Render(l))
		default:
			out = append(out, "  "+sty.dim.Render(l))
		}
	}
	if hidden > 0 {
		out = append(out, sty.faint.Render("  "+moreNote(hidden, expandable)))
	}
	return strings.Join(out, "\n")
}

// prettyInputFor is prettyInput with a third-party tool's argument values
// held back until the entry is expanded.
//
// summarizeInput already names the keys and not the values for an MCP
// tool, because those values often carry a credential the model copied
// out of context and the permission line lands in scrollback and in
// screenshots. The prompt body underneath it printed the whole JSON —
// so the thing the one-line summary was careful about was on screen two
// lines below it, and the comment saying the values were "one expand
// away" was describing something that was not true.
func prettyInputFor(name, raw string, expanded bool) string {
	if expanded || !strings.HasPrefix(name, "mcp__") {
		return prettyInput(raw)
	}
	return elidedInput(raw)
}

// elidedInput renders an argument object's keys with each value replaced
// by its type and size. The shape is what tells the user whether to
// approve the call; the contents are what must not be shown for them.
// Numbers, booleans and null are printed as they are — a credential is
// not one of those, and a page number or a flag is worth seeing.
func elidedInput(raw string) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &obj) != nil {
		return "(arguments hidden — ctrl+o to show)"
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "  %q: %s\n", k, elidedValue(obj[k]))
	}
	b.WriteString("}\nvalues hidden — ctrl+o to show")
	return b.String()
}

func elidedValue(v json.RawMessage) string {
	var x any
	if json.Unmarshal(v, &x) != nil {
		return "…"
	}
	switch t := x.(type) {
	case string:
		return fmt.Sprintf("<string, %d chars>", len([]rune(t)))
	case []any:
		return fmt.Sprintf("<array, %d items>", len(t))
	case map[string]any:
		return fmt.Sprintf("<object, %d keys>", len(t))
	case bool, float64, nil:
		return string(v)
	}
	return "…"
}

func prettyInput(raw string) string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}

// clipSlack is how many lines a collapse must save to be worth it: the
// "… (N more lines, ctrl+o to expand)" line costs one line and a decision,
// so hiding two or three is a worse deal than showing them.
const clipSlack = 4

// expandedLines is how much of a tool result ctrl+o shows. It was sixty,
// which left four hundred and forty lines of a five-hundred line command
// behind a key that, pressed again, folds the entry instead.
const expandedLines = 400

// clipTool clips a tool result to max lines, but only when that hides at
// least clipSlack of them.
func clipTool(s string, max int, expandable bool) string {
	if len(strings.Split(s, "\n")) < max+clipSlack {
		return s
	}
	return clipNote(s, max, expandable)
}

// tailLines keeps the last max lines of s: what an error ends with is
// what says why it failed.
func tailLines(s string, max int) string {
	lines := strings.Split(s, "\n")
	if len(lines) < max+clipSlack {
		return s
	}
	return fmt.Sprintf("… +%d lines\n", len(lines)-max) + strings.Join(lines[len(lines)-max:], "\n")
}

// moreNote stands for the lines a block does not show. ctrl+o folds an
// entry that is already expanded, so offering it there named a key that
// does the opposite of what the line promised.
func moreNote(n int, expandable bool) string {
	if expandable {
		return fmt.Sprintf("… (%d more lines, ctrl+o to expand)", n)
	}
	return fmt.Sprintf("… (%d more lines; the model received all of it)", n)
}

func clipNote(s string, lines int, expandable bool) string {
	parts := strings.Split(s, "\n")
	if len(parts) <= lines {
		return s
	}
	return strings.Join(parts[:lines], "\n") + "\n" + moreNote(len(parts)-lines, expandable)
}

// toolLines asks the tool how its result should read. A tool that says
// nothing — every MCP tool, and every tool that has nothing special to
// say — falls back to the generic fold.
func (t *transcript) toolLines(e *entry, body string, o renderOpts, max int) []string {
	if o.renderer == nil || e.isError {
		return nil
	}
	r, ok := o.renderer(e.call.Name)
	if !ok {
		return nil
	}
	return r.RenderResult(json.RawMessage(e.inputJSON()), body, tool.RenderContext{
		Expanded: o.expand(e),
		Max:      max,
		Prev:     t.previousResult(e),
		Cwd:      o.cwd,
	})
}

// previewCall asks a tool what a call would do, for a call whose
// arguments have finished streaming but which has not run yet. The edit
// tools answer with a unified diff against the file on disk; anything
// else, and any error, answers with nothing.
func (m *model) previewCall(name string, input []byte) string {
	if m.opts.Agent == nil || m.opts.Agent.Tools == nil {
		return ""
	}
	t, ok := m.opts.Agent.Tools.Get(name)
	if !ok {
		return ""
	}
	pv, ok := t.(tool.Previewer)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(m.life, 500*time.Millisecond)
	defer cancel()
	out, err := pv.Preview(ctx, input)
	if err != nil {
		return ""
	}
	return out
}

// touchesCall is the files a call would edit, as its tool resolves them
// (see tool.Toucher), or nil.
func (m *model) touchesCall(name string, input []byte) []string {
	if m.opts.Agent == nil || m.opts.Agent.Tools == nil {
		return nil
	}
	t, ok := m.opts.Agent.Tools.Get(name)
	if !ok {
		return nil
	}
	tc, ok := t.(tool.Toucher)
	if !ok {
		return nil
	}
	paths, err := tc.Touches(input)
	if err != nil {
		return nil
	}
	return paths
}

// toolRenderer finds the tool behind a call when it knows how to present
// itself in the transcript (see tool.Renderer). MCP and user-supplied
// tools do not, and get the generic rendering.
func (m *model) toolRenderer(name string) (tool.Renderer, bool) {
	if m.opts.Agent == nil || m.opts.Agent.Tools == nil {
		return nil, false
	}
	t, ok := m.opts.Agent.Tools.Get(name)
	if !ok {
		return nil, false
	}
	r, ok := t.(tool.Renderer)
	return r, ok
}
