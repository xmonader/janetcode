package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// verdictBrief reduces a verdict line ("✓ verified: 2 files edited …")
// to its mark and name for the status bar.
func verdictBrief(line string) string {
	if line == "" {
		return ""
	}
	if i := strings.Index(line, ":"); i > 0 {
		line = line[:i]
	}
	return strings.TrimSpace(line)
}

// filesChangedLastTurn counts distinct files the last turn changed, from
// the provenance record.
func (m *model) filesChangedLastTurn() int {
	if m.opts.Agent == nil || !m.opts.Agent.LastTurnMutated() {
		return 0
	}
	changes := m.opts.Agent.Changes()
	last := 0
	for _, c := range changes {
		if c.Turn > last {
			last = c.Turn
		}
	}
	files := map[string]bool{}
	for _, c := range changes {
		if c.Turn == last && !c.Undone {
			files[c.Path] = true
		}
	}
	return len(files)
}

// goalCache is the goal note the status line last drew, and the size of
// the log it was folded from.
type goalCache struct {
	events int
	line   string
	known  bool
}

// goalLine is the status line's note about the session's goal. Finding it
// means copying the whole event log (Events is a snapshot, for safety
// against the turn goroutine appending) and folding every goal record out
// of it — on a session of two thousand events, 700 KB and a quarter of a
// millisecond, on every frame, to print the same eight words. The answer
// is kept until the log grows, which is the only thing that can change
// it. A log that cannot be counted cheaply is folded every time, as
// before.
func (m *model) goalLine() string {
	ag := m.opts.Agent
	if ag == nil || ag.Log == nil {
		return ""
	}
	counter, ok := ag.Log.(interface{ EventCount() int })
	if ok && m.goal.known && m.goal.events == counter.EventCount() {
		return m.goal.line
	}
	line := ""
	if g := agent.ActiveGoal(ag.Log.Events()); g != nil {
		line = fmt.Sprintf("goal %s round %d/%d (/goal pause)", g.ID, g.Rounds, g.MaxRounds)
	}
	if ok {
		m.goal = goalCache{events: counter.EventCount(), line: line, known: true}
	}
	return line
}

// liveWork names background jobs and subagents still running, for the
// status bar; both are otherwise invisible until they finish.
func (m *model) liveWork() string {
	var parts []string
	if m.opts.Jobs != nil {
		n := 0
		for _, j := range m.opts.Jobs.List() {
			if !j.Done {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, noteJob+textfmt.Plural(n, "job")+" (/jobs)")
		}
	}
	if s := m.goalLine(); s != "" {
		parts = append(parts, s)
	}
	if task := m.taskTool(); task != nil {
		kids := task.Children()
		running := 0
		var last agent.ChildInfo
		for _, k := range kids {
			if !k.Done {
				running++
				last = k
			}
		}
		switch {
		case running > 0 && last.Description != "" && last.Last != "":
			parts = append(parts, textfmt.Plural(running, "subagent")+": "+last.Description+" · "+last.Last+" (/agents)")
		case running > 0:
			parts = append(parts, textfmt.Plural(running, "subagent")+" running (/agents)")
		case len(kids) > 0:
			parts = append(parts, textfmt.Plural(len(kids), "subagent")+" (/agents)")
		}
	}
	return strings.Join(parts, " · ")
}

// footerNotice is the one reserved row above the input: what the prompt
// is waiting for, or what is queued behind the running turn. It is always
// exactly one line, blank when there is nothing.
func (m *model) footerNotice() string {
	room := m.width - 4
	switch {
	case m.mode() == modeDeny:
		// The keys are the part that must survive a narrow window: a
		// clipped "enter s" left the user not knowing esc skips the reason.
		head := "  " + m.styles.warn.Bold(true).Render("denied "+m.pending.call.Name)
		tail := " · tell the model why (optional) · enter sends · esc skips"
		if lipgloss.Width(head)+lipgloss.Width(tail) > m.width-1 {
			tail = " · why? enter sends · esc skips"
		}
		return fitLine(head+m.styles.dim.Render(tail), m.width-1)
	case m.pending != nil:
		// The prompt owns the row, but messages typed meanwhile are still
		// waiting; their count is kept in view, and the call's line is
		// the part clipped to make room for it.
		if n := len(m.turn.queued); n > 0 {
			tail := m.styles.faint.Render(" · " + strings.TrimSuffix(i18n.Tf("queued %d · ", n), " · "))
			return m.permissionNotice(room-lipgloss.Width(tail)) + tail
		}
		return m.permissionNotice(room)
	case len(m.turn.steering) > 0 && len(m.turn.queued) > 0:
		return fitLine("  "+m.styles.warn.Render(fmt.Sprintf("steering %d", len(m.turn.steering)))+m.styles.faint.Render(fmt.Sprintf(" · queued %d · ", len(m.turn.queued)))+m.styles.dim.Render(textfmt.OneLine(m.turn.queued[len(m.turn.queued)-1])), room)
	case len(m.turn.steering) > 0:
		return fitLine("  "+m.styles.warn.Render("steering ")+m.styles.dim.Render(textfmt.OneLine(m.turn.steering[len(m.turn.steering)-1])), room)
	case len(m.turn.queued) > 0:
		// What it is waiting for, and the other thing it could have been:
		// the row is where somebody looks after pressing enter and
		// finding the message has not gone anywhere yet.
		// The message is clipped first so the keys survive: a long
		// message used to push "up takes it back" off an 80-column row.
		hint := i18n.T(" · sends when this turn ends · up takes it back, ctrl+s steers it into this turn")
		if room < 110 {
			hint = i18n.T(" · waits for this turn · ↑ takes back · ctrl+s steers")
		}
		msgRoom := max(10, room-lipgloss.Width(hint)-17)
		return fitLine("  "+m.styles.faint.Render(i18n.Tf("queued %d · ", len(m.turn.queued)))+m.styles.dim.Render(truncateLine(textfmt.OneLine(m.turn.queued[len(m.turn.queued)-1]), msgRoom))+m.styles.faint.Render(hint), room)
	case m.notice.live():
		return fitLine("  "+m.styles.dim.Render(m.notice.text), room)
	}
	if m.keyRowShown() {
		return m.keyRow(room - 2 - m.gutter())
	}
	return ""
}

// statusMode is the compact label for the current permission mode, shown
// on the status line so a shift+tab does not have to dump a paragraph
// into the transcript.
func (m *model) statusMode() string {
	ag := m.opts.Agent
	if ag == nil {
		return "ask"
	}
	switch modes := ag.Settings(); {
	case ag.Away():
		return "AWAY"
	case modes.PlanMode:
		return "PLAN"
	case modes.ReadOnly:
		return "READ-ONLY"
	case modes.AutoApprove:
		return "YOLO"
	case modes.AutoMode:
		return "AUTO"
	case modes.AutoEdits:
		return "EDITS"
	default:
		return "ask"
	}
}

func (m *model) statusModeHint() string {
	switch m.statusMode() {
	case "PLAN":
		return i18n.T("reads only · writes a plan · /plan approve runs it")
	case "READ-ONLY":
		return i18n.T("inspect only")
	case "AWAY":
		return i18n.T("away · tools run without asking, questions get an assumption")
	case "YOLO":
		return i18n.T("tools run without asking")
	case "AUTO":
		return i18n.T("edits and known-safe reads run · other commands ask")
	case "EDITS":
		return i18n.T("file changes go through · commands ask")
	default:
		return i18n.T("edits and commands ask first")
	}
}

// noteMode puts the mode explanation on the status line instead of in
// the transcript. The mode token itself is always drawn by statusState.
func (m *model) noteMode() {
	m.note(m.statusModeHint())
}

// note puts a one-line acknowledgement on the status line. Toggles,
// titles, forks, copies and "started X" used to append to the
// conversation; they belong here with the mode chrome. Multi-line
// reports (/help, /inspect, /doctor, /btw's answer) stay on the transcript.
func (m *model) note(s string) {
	m.status = strings.TrimSpace(s)
}

// statusState is the persistent left-hand chrome: mode, sandbox, remote
// workspace. It stays on every frame so toggling those does not have to
// print into the conversation.
func (m *model) statusState() string {
	s := m.statusChips()
	if !m.opts.Plain {
		// The mode leads the line, so it is found in the same place
		// whatever else is on it.
		return m.modeBadge() + " " + s
	}
	mode := m.statusMode()
	st := m.styles.faint
	if mode != "ask" {
		st = m.styles.key
	}
	head := st.Render(mode)
	if m.side != nil {
		head = m.styles.warn.Bold(true).Render("SIDE") + m.styles.faint.Render(" · ") + head
	}
	return head + m.styles.faint.Render(" · ") + s
}

// modeBadge is the permission mode, coloured by what it lets through: calm
// for the modes that change nothing, neutral while everything asks, amber
// when edits go through, red when nothing asks. With colours off the
// brackets mark it.
func (m *model) modeBadge() string {
	mode := m.statusMode()
	if lipgloss.ColorProfile() == termenv.Ascii {
		return "[" + mode + "]"
	}
	col := m.styles.col
	var c lipgloss.AdaptiveColor
	switch mode {
	case "PLAN", "READ-ONLY":
		c = col.ok
	case "EDITS", "AUTO":
		c = col.warn
	case "YOLO", "AWAY":
		c = col.err
	default:
		return lipgloss.NewStyle().Foreground(col.headFg).Background(col.headBg).Render(" " + mode + " ")
	}
	st := lipgloss.NewStyle().Foreground(c).Bold(true)
	if bg, ok := tint(c, 0.2); ok {
		st = st.Background(bg)
	} else {
		st = st.Reverse(true)
	}
	return st.Render(" " + mode + " ")
}

// statusChips is what else stands beside the mode, each followed by a
// separator.
func (m *model) statusChips() string {
	var s string
	if !m.opts.Plain && m.side != nil {
		s += m.styles.warn.Bold(true).Render(" · SIDE")
	}
	if chip := m.vimChip(); chip != "" {
		s += m.styles.faint.Render(" · ") + chip
	}
	// A dry run is not a permission mode — it sits on top of whichever
	// one is set — but nothing on screen would otherwise say that the
	// edits the transcript shows never reached the disk.
	if ag := m.opts.Agent; ag != nil && ag.DryRunOn() {
		s += m.styles.key.Render(" · DRY RUN")
	}
	// A tier above the provider's own default is a standing choice about
	// what every call costs, so it sits with the mode rather than being
	// something you have to run /effort to remember.
	if ag := m.opts.Agent; ag != nil {
		if e := ag.Settings().Effort; e != "" {
			s += m.styles.faint.Render(" · effort:" + e)
		}
	}
	if ag := m.opts.Agent; ag != nil && ag.Sandbox != nil && ag.Sandbox.Enabled() {
		// The profile is the part that says what is actually confined,
		// so the chrome names it rather than only that there is a box.
		s += m.styles.faint.Render(" · sandbox:" + ag.Sandbox.ProfileName())
	}
	if ws := m.opts.Workspace; ws != nil && !ws.Local() {
		s += m.styles.faint.Render(" · " + ws.Kind())
	}
	// File admission narrows what the model may edit to a list, and a
	// list the user cannot see is no better than none: the mode and the
	// count stay in view, /admit names the files.
	if ws := m.opts.Workspace; ws != nil {
		if pol := ws.Admission(); pol.Explicit() {
			edit, _ := pol.Lines()
			s += m.styles.key.Render(fmt.Sprintf(" · files:explicit(%d)", len(edit)))
		}
	}
	// Untrusted content in the context changes what will ask from here
	// on, so it stays in view for as long as it holds (/egress says why).
	if ag := m.opts.Agent; ag != nil {
		if b := ag.TaintBadge(); b != "" {
			s += m.styles.warn.Render(" · " + b)
		}
	}
	// Each chip was written with the separator before it; turn that round.
	if s == "" {
		return ""
	}
	sep := m.styles.faint.Render(" · ")
	return strings.Replace(s, " · ", "", 1) + sep
}

// quietSince is how long a turn may produce nothing before the status
// line says so. Under it, silence is ordinary: a model call that answers
// in a few seconds has not stalled. Past it the gap is the whole story —
// on a slow endpoint a single call went two and a half minutes without a
// byte, and the spinner said exactly what it says on a fast one.
const quietSince = 10 * time.Second

// quietNote is the status line's " · quiet 47s", or "" while the turn is
// still producing.
func quietNote(d time.Duration) string {
	if d < quietSince {
		return ""
	}
	return " · quiet " + textfmt.Duration(d.Round(time.Second))
}

// usagePart is the session's token counts for the status line: what was
// sent, what came back, and how much of the input was served from the
// provider's cache. /stats and /usage have always been able to say this;
// the status line could not, so the one number a long turn changes
// fastest was the one thing you had to stop and ask for.
func (m *model) usagePart() string {
	u := m.opts.Agent.UsageSnapshot()
	if u.InputTokens+u.OutputTokens+u.CacheReadTokens == 0 {
		return ""
	}
	return m.styles.faint.Render(fmt.Sprintf("↑%s ↓%s ⧉%s",
		textfmt.Tokens(u.InputTokens), textfmt.Tokens(u.OutputTokens), textfmt.Tokens(u.CacheReadTokens)))
}

// costPart is what the session has spent so far, for the status line:
// the per-turn figure in the status text is replaced by the next note,
// and a running total was otherwise only behind /cost. An estimate from
// list prices says so ("est."), as the per-turn figure does; with a
// /budget ceiling the spend is shown against it, and warns once most of
// it is gone. Nothing is shown when nothing prices the model: "$?" on
// every frame would say less than /cost explains.
func (m *model) costPart() string {
	a := m.opts.Agent
	usd, _, _, _ := a.SessionCost()
	s, ok := a.CostLabel()
	if !ok || (usd == 0 && a.UsageSnapshot() == (llm.Usage{})) {
		return ""
	}
	style := m.styles.faint
	if ceiling := a.MaxCost(); ceiling > 0 {
		s += " of " + llm.FormatUSDPrecise(ceiling)
		if usd >= 0.8*ceiling {
			style = m.styles.warn
		}
	}
	return style.Render(s)
}

func (m *model) statusView() string {
	var left string
	switch {
	case m.mode() == modeDeny:
		left = m.styles.warn.Render("● denied · waiting for your reason")
	case m.pending != nil && m.pending.typedOver():
		left = m.styles.warn.Render("● approval needed · pause typing to answer it")
	case m.pending != nil:
		left = m.styles.warn.Render("● approval needed")
	case m.hsearch != nil:
		left = m.styles.key.Render(m.searchStatus())
	case m.fbar != nil:
		left = m.styles.key.Render(m.findStatus())
	case m.paused():
		// No spinner: nothing is working.
		left = m.styles.warn.Render("‖ " + m.opts.Agent.PauseStatus())
		if !m.tight() {
			left += m.styles.dim.Render(" · " + textfmt.Duration(m.elapsed()) + " · esc to cancel")
		}
	case m.turn.running && m.tight():
		phase := m.turn.phaseText()
		if p := m.opts.Agent.PauseStatus(); p != "" {
			phase = p
		}
		left = m.spinner.View() + " " + m.styles.dim.Render(phase)
	case m.turn.running:
		el := textfmt.Duration(m.elapsed())
		hint := quietNote(m.turn.quietFor())
		// The key row says these when it is there.
		if !m.keyRowShown() {
			hint += " · esc to cancel"
			// Only while there is something to promote: a key that does
			// nothing is worse than no key.
			if k := m.keys.First(keymap.Background); k != "" && len(m.opts.Running.List()) > 0 {
				hint += " · " + k + " backgrounds it"
			}
		}
		hint += m.shellInputHint()
		phase := m.turn.phaseText()
		if p := m.opts.Agent.PauseStatus(); p != "" {
			// First, so a narrow line cuts the rest before it.
			phase = p + " · " + phase
		}
		left = m.spinner.View() + " " + m.styles.dim.Render(phase+" · "+el+hint)
	case m.limit.wait.Pending():
		left = m.styles.warn.Render(m.limit.wait.Status())
	case m.side != nil && m.side.running:
		left = m.spinner.View() + " " + m.styles.dim.Render("answering · "+textfmt.Duration(time.Since(m.side.started))+" · esc to cancel")
	case m.status != "" && m.status == m.waste:
		// Money going to waste is not one more quiet note.
		left = m.styles.warn.Render(m.status)
	case m.status != "":
		left = m.styles.dim.Render(m.status)
	case m.side != nil:
		left = m.styles.dim.Render("side conversation · /side done leaves")
	case m.opts.Agent.Settings().Provider == nil:
		// "ready" with nothing to send to was a promise the next
		// prompt broke.
		left = m.styles.warn.Render("not connected · /connect picks a provider")
	default:
		left = m.styles.faint.Render("ready")
	}
	left = m.statusState() + left
	if live := m.liveWork(); live != "" {
		left += m.styles.warn.Render(" · " + live)
	}
	// The gauge keeps its place whatever else happens. The scroll hint and
	// the cache rate are next to it only while the status text still has
	// room to say something; the cache rate goes first, then the hint.
	parts := []string{}
	if !m.pinned {
		parts = append(parts, m.styles.warn.Render("↓ pgdn for latest"))
	}
	// In a short window the cache rate is the first thing to go: the
	// scroll hint and the gauge both say something you must act on.
	cache := ""
	if pct, ok := m.opts.Agent.CacheRate(); ok && !m.tight() {
		cache = m.styles.faint.Render(fmt.Sprintf("cache %d%%", pct))
	}
	// The status line shares the gutter: its left margin is the gutter, or
	// the single space it has always had when the gutter has collapsed.
	lead := m.gutter()
	if lead < 1 {
		lead = 1
	}
	// The token counts and the gauge's figures are worth room, but never
	// the status text's room: a number can be asked for with /usage, and
	// the message on the left cannot. Both are tried from richest to
	// plainest, and the first combination that leaves the text uncut
	// wins; if nothing does, the plainest is drawn and the text yields as
	// it always has.
	// The spend outlasts the token counts: it is shorter and it is the
	// figure people watch, so the counts go first and the cost after.
	cost := m.costPart()
	usage := cost
	if !m.tight() {
		if u := m.usagePart(); u != "" {
			usage = strings.TrimSpace(cost + "  " + u)
		}
	}
	// The plan figure stands with the spend once it is running out, and
	// with the token counts until then.
	if q, high := m.quotaPart(); q != "" {
		if high {
			cost = strings.TrimSpace(q + "  " + cost)
		}
		if high || !m.tight() {
			usage = strings.TrimSpace(q + "  " + usage)
		}
	}
	gauges := m.contextGauges()
	build := func(c, u, g string) []string {
		p := append([]string{}, parts...)
		if c != "" {
			p = append(p, c)
		}
		if u != "" {
			p = append(p, u)
		}
		return append(p, g)
	}
	// The cache rate is the first to yield, before the token counts and
	// the gauge's figures: a status cut to "/undo…" beside "cache 32%"
	// kept the least useful of them.
	chosen := build("", "", gauges[len(gauges)-1])
	// What yields, in order: the cache rate, the token counts, the bar,
	// the spend, and last the gauge's figures. The gauge's medium wording
	// ("ctx 8.7k (10%) · compacts at 80k") says how much room is left, so
	// it outranks the raw token counts, which drop before it gives way to
	// the bare percentage; the spend outranks the token counts and the
	// bar. Indices into gauges: 0 the bar, 1 the figures, 2 the percentage.
	for _, t := range []struct {
		c, u string
		g    int
	}{
		{cache, usage, 0}, {cache, usage, 1}, {"", usage, 0}, {"", usage, 1},
		{"", cost, 0}, {"", cost, 1}, {"", cost, 2},
		{"", "", 0}, {"", "", 1}, {"", "", 2},
	} {
		cand := build(t.c, t.u, gauges[min(t.g, len(gauges)-1)])
		if m.width-lipgloss.Width(strings.Join(cand, "  "))-lead-2 >= lipgloss.Width(left) {
			chosen = cand
			break
		}
	}
	parts = chosen
	const leastStatus = 12
	for len(parts) > 1 && lipgloss.Width(strings.Join(parts, "  ")) > m.width-leastStatus {
		parts = append(parts[:len(parts)-2], parts[len(parts)-1])
	}
	right := strings.Join(parts, "  ")
	// The status text yields to the gauge, however little is left of it.
	// Its room counts the margin, the gap and the trailing space: leaving
	// the margin out let the line overflow by the gutter, and the final
	// fit below cut the gauge's figure to "45…".
	if avail := m.width - lipgloss.Width(right) - lead - 2; lipgloss.Width(left) > avail {
		left = fitLine(left, avail)
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - lead - 1
	if gap < 1 {
		gap = 1
	}
	return on(m.styles.surf.block, fitLine(strings.Repeat(" ", lead)+left+strings.Repeat(" ", gap)+right+" ", m.width), m.width)
}

// contextGauges are the gauge's wordings, richest first: the bar with the
// figures and the percentage, the figures and the percentage, then the
// percentage alone. It shows how full the context is relative to the
// compaction threshold — which is not the model's window, it is where
// compaction runs. It is the one thing on the status line that never
// gives way, so the last wording is always drawable.
func (m *model) contextGauges() []string {
	// While a turn runs the history belongs to the turn goroutine; the
	// gauge reads the estimate the agent published instead.
	if m.opts.Agent.Settings().Provider == nil {
		// Before /connect there is no model and no threshold worth
		// measuring against; the figures changed the moment one was
		// picked.
		return []string{""}
	}
	est := m.opts.Agent.TokenEstimate()
	if !m.turn.running {
		est = m.opts.Agent.EstimateTokens()
	}
	limit := m.opts.Agent.CompactThreshold()
	if limit <= 0 {
		return []string{m.styles.faint.Render("ctx " + textfmt.Tokens(est))}
	}
	pct := est * 100 / limit
	if pct > 100 {
		pct = 100
	}
	style := m.styles.faint
	switch {
	case pct >= 85:
		style = m.styles.err
	case pct >= 60:
		style = m.styles.warn
	}
	bare := style.Render(fmt.Sprintf("ctx %d%%", pct))
	if m.width < 50 {
		return []string{bare}
	}
	// The figures the percentage is of: a bare "12%" says nothing about
	// whether the next file read is affordable.
	// The figure after the estimate is where compaction runs, not the
	// model's window; written as "7.5k/80k" it read as the window, which
	// /connect reports as something else entirely.
	sized := style.Render(fmt.Sprintf("ctx %s (%d%%) · compacts at %s", textfmt.Tokens(est), pct, textfmt.Tokens(limit)))
	const cells = 10
	filled := pct * cells / 100
	bar := strings.Repeat("▰", filled) + strings.Repeat("▱", cells-filled)
	full := style.Render(fmt.Sprintf("ctx %s %s · compacts at %s", bar, textfmt.Tokens(est), textfmt.Tokens(limit)))
	return []string{full, sized, bare}
}

// inputBox is the border the input box wears in the current state; the
// comment in styles.go says what each colour means.
func (m *model) inputBox() lipgloss.Style {
	switch {
	case m.pending != nil, m.side != nil:
		return m.styles.boxWarn
	case m.turn.running:
		return m.styles.boxBusy
	}
	return m.styles.boxIdle
}

// placeholder is the hint shown in an empty input box. It names the same
// states the border colours in styles.go do, and is recomputed every frame
// so no transition can leave a stale hint behind.
// fitPhrase picks the longest of several wordings of the same thing that
// fits the space, rather than cutting the longest one mid-phrase. A
// narrow window used to offer "· / for" where it meant "· / for
// commands".
func fitPhrase(room int, options ...string) string {
	for _, o := range options {
		if lipgloss.Width(o) <= room {
			return o
		}
	}
	if len(options) == 0 {
		return ""
	}
	return truncateLine(options[len(options)-1], room)
}

func (m *model) placeholder() string {
	// The box draws "❯ " before the textarea's own width.
	room := m.input.Width() - 2
	switch {
	case m.mode() == modeDeny:
		// The keys are on the notice row above, which stays while you
		// type; saying them here too printed them twice.
		return fitPhrase(room,
			"Why? the model reads this (optional)",
			"Why? (optional)",
			"Why?")
	case m.pending != nil:
		return m.pendingKeys()
	case m.opts.Agent.Settings().Provider == nil:
		return fitPhrase(room, "No provider yet · /connect picks one", "/connect")
	case m.side != nil && m.side.running:
		return fitPhrase(room, "the side answer is coming · esc cancels it", "esc cancels")
	case m.side != nil:
		return fitPhrase(room,
			"Ask on the side · /side keep brings the last answer back · /side done discards",
			"Ask on the side · /side done discards",
			"Ask on the side")
	case m.turn.running && m.keyRowShown():
		return fitPhrase(room, i18n.T("Type to queue your next message"), "")
	case m.turn.running:
		// Both intents, at every width. Queueing and steering are one
		// keystroke apart and the difference — after this turn, or into
		// it — is invisible unless the box says so, so the shortest
		// wording still names both keys and drops everything else.
		return fitPhrase(room,
			"enter queues a message for when this turn ends · ctrl+s steers it into this one · esc cancels",
			"enter queues for after this turn · ctrl+s steers into it · esc cancels",
			"enter queues · ctrl+s steers · esc cancels",
			"enter queues · ctrl+s steers")
	case m.opts.Agent.Settings().PlanMode:
		return fitPhrase(room,
			"Plan mode: describe the change · /plan approve runs the plan",
			"Plan mode · /plan approve runs it",
			"Plan mode")
	case m.opts.Agent.Settings().AutoMode:
		return fitPhrase(room,
			"Auto: in-workspace edits and known-safe reads run · other commands ask",
			"Auto · edits and known-safe reads run",
			"Auto")
	case m.opts.Agent.Settings().ReadOnly:
		return fitPhrase(room,
			"Read-only: the model can inspect but change nothing",
			"Read-only · nothing is changed",
			"Read-only")
	}
	return fitPhrase(room, defaultPlaceholder,
		"Ask for a change or a fix · / for commands",
		"/ for commands")
}

// menuHead is a menu row's name and arguments as plain text, the part the
// help column is aligned after.
func menuHead(c command) string {
	if args := menuArgs(c); args != "" {
		return c.name + " " + args
	}
	return c.name
}

func (m *model) footerView() string {
	// One row above the input is always there, blank when there is
	// nothing to say. Notices used to push the prompt down as they
	// arrived and pull it up as they went, so the box moved under the
	// cursor while typing. A permission prompt uses that row and keeps
	// this box, so the transcript does not move.
	parts := []string{m.footerNotice()}
	if m.mode() == modeShell {
		parts[0] = m.shellInputNotice()
	}
	if imp := m.permissionImpact(); imp != "" {
		parts = append(parts, imp)
	}
	for _, w := range m.permissionWhyRows() {
		parts = append(parts, m.styles.dim.Render(w))
	}
	// The command menu and the @path menu are the same menu: same rows,
	// same highlight, same footer line, same height whatever is in them.
	if m.mode() == modePrompt {
		if c, idx := m.menu(); len(c) > 0 {
			rows := m.menuRows()
			start := 0
			if idx >= rows {
				start = idx - rows + 1
			}
			end := min(len(c), start+rows)
			// The help starts in one column for the rows on screen, so
			// the eye reads down a list rather than zigzagging; a
			// long name/args pair past a third of the width just
			// pushes its own help along instead of the whole column.
			col := 0
			for i := start; i < end; i++ {
				col = max(col, lipgloss.Width(menuHead(c[i])))
			}
			col = min(col, max(16, m.width/3))
			for i := start; i < end; i++ {
				cmd := c[i]
				desc := cmd.short
				if desc == "" {
					desc = m.commandDesc(cmd, false)
				}
				mark, name, help := "  ", m.styles.key.Render(cmd.name), m.styles.faint.Render(desc)
				if i == idx {
					mark, name, help = m.styles.accent.Render("▸ "), m.styles.key.Bold(true).Render(cmd.name), m.styles.dim.Render(desc)
				}
				head := name
				if args := menuArgs(cmd); args != "" {
					head += " " + m.styles.dim.Render(args)
				}
				pad := strings.Repeat(" ", max(0, col-lipgloss.Width(menuHead(cmd))))
				line := fitLine(mark+head+pad+"  "+help, m.width-1-m.gutter())
				if i == idx {
					line = on(m.styles.surf.chosen, line, m.width-1-m.gutter())
				}
				parts = append(parts, zoneMark("menu:"+strconv.Itoa(i))+line)
			}
			for i := end - start; i < rows; i++ {
				parts = append(parts, "")
			}
			// An argument menu only offers: enter sends what is typed
			// (see keyEnter), so it must not say enter takes the row.
			accept := "tab or enter accepts"
			if m.comp.args {
				accept = "tab accepts · enter sends what is typed"
			}
			parts = append(parts, m.styles.faint.Render(m.menuFooter(idx, len(c), accept)))
		}
	}
	box := m.inputBox()
	prompt := m.styles.accent.Render("❯ ")
	switch {
	case m.pending != nil:
		prompt = m.styles.warn.Render("❯ ")
	case m.turn.running:
		prompt = m.styles.faint.Render("❯ ")
	}
	m.input.Placeholder = m.placeholder()
	lines := strings.Split(m.input.View(), "\n")
	if n := m.inputHeight(); n < len(lines) {
		lines = lines[:n] // the rest is the textarea's blank padding
	}
	for i := range lines {
		if i == 0 {
			lines[i] = prompt + lines[i]
		} else {
			lines[i] = "  " + lines[i]
		}
	}
	// A permission prompt's choices take the box, marker and all.
	if c := m.choiceLines(); c != nil {
		lines = c
	}
	if m.mode() == modeShell {
		lines = m.shellInputLines()
	}
	input := box.Width(m.width - 2 - m.gutter()).Render(strings.Join(lines, "\n"))
	if m.side != nil {
		input = m.sideTitle(box, input)
	}
	parts = append(parts, input)
	parts = append(parts, m.statusLineView()...)
	out := strings.Join(parts, "\n")
	// The whole footer — the notice row, the menu and the input box —
	// shares the gutter with the transcript and header above it.
	if g := m.gutter(); g > 0 {
		out = indent(out, strings.Repeat(" ", g))
	}
	return out
}

// keyLine colours a permission prompt's key line: each key (y, a, r, e, n,
// c at the start of a segment) bold in the warning colour, the words
// after it faint. The segments are the ones permissionKeysAt joins, with
// three spaces, two spaces or " · " between them.
func keyLine(sty *styles, s string) string {
	key := sty.warn.Bold(true)
	var sb strings.Builder
	rest := 0
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune("yarenc", rune(s[i])) {
			continue
		}
		start := i == 0 || strings.HasSuffix(s[:i], "  ") || strings.HasSuffix(s[:i], "· ")
		end := i+1 == len(s) || s[i+1] == ' '
		if !start || !end {
			continue
		}
		// Each key and what it does is a zone a click answers with (see
		// zones.go); the separator before the next one belongs to none.
		gap := s[rest:i]
		j := len(strings.TrimRight(gap, " ·"))
		sb.WriteString(sty.faint.Render(gap[:j]))
		if rest > 0 {
			sb.WriteString(zoneMark(""))
		}
		sb.WriteString(sty.faint.Render(gap[j:]))
		sb.WriteString(zoneMark("perm:" + s[i:i+1]))
		sb.WriteString(key.Render(s[i : i+1]))
		rest = i + 1
	}
	// The last key's words end at the next separator: what follows, the
	// "(ctrl+o expands)" note, answers nothing.
	tail := s[rest:]
	k := len(tail)
	for _, sep := range []string{"  ", " · "} {
		if j := strings.Index(tail, sep); j >= 0 && j < k {
			k = j
		}
	}
	sb.WriteString(sty.faint.Render(tail[:k]))
	sb.WriteString(zoneMark(""))
	sb.WriteString(sty.faint.Render(tail[k:]))
	return sb.String()
}
