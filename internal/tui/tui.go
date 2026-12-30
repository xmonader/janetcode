// Package tui is the interactive terminal interface built on bubbletea.
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/project"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

type model struct {
	opts Options
	// life ends when the window does. Every turn, background command and
	// server this session starts derives its context from it, so quitting
	// stops them rather than leaving them running against a program that
	// is no longer there.
	life    context.Context
	endLife context.CancelFunc
	// turnsAtSwitch is the agent's turn count when the current session
	// was opened in this process, so the exit summary counts the turns
	// of that session and not every turn since launch; leftSessions are
	// the sessions with something in them that /clear, /fork or /resume
	// moved away from, so the summary can still name them.
	turnsAtSwitch int
	// turnCostStart is the session cost when the running turn started,
	// so the turn reports what it added (see EvTurnDone).
	turnCostStart float64
	turnCostKnown bool
	leftSessions  []*session.Session
	// voiceStop is open while /voice records; closing it stops the
	// recording and starts the transcription.
	voiceStop chan struct{}
	// styles is what every view draws with; a theme switch replaces it.
	styles *styles
	// quitArmedAt is when ctrl+c was last pressed while idle.
	quitArmedAt time.Time
	// lastTyped is when a key last went into the composer.
	lastTyped time.Time
	// pendingClosedAt is when the last permission prompt closed.
	pendingClosedAt time.Time
	// byHand are the prompts typed at the composer and not yet sent: a
	// turn made of one may use the approver model (agent.PersonTyped),
	// one the harness or a command wrote may not.
	byHand      map[string]bool
	approver    *tuiApprover
	asker       *tuiAsker
	asking      *askState
	secreting   *secretState // the private prompt for a secret the model asked for
	holding     *holdState   // a message held until the user says how to send its credential
	waitingAsks []askMsg     // questions that arrived while others were up, in order
	// send delivers messages from background goroutines into the loop.
	send func(tea.Msg)
	// team is what a running agent team has said and is not yet shown.
	team teamNews
	// titleGen invalidates generated titles once the user set one.
	titleGen int

	transcript *transcript
	queue      *eventQueue
	viewport   scroller
	// drag is a mouse selection in progress (see selection.go).
	drag drag
	// click counts presses toward a double or triple click.
	click clicks
	// barDrag is a grab of the transcript's scrollbar thumb (see scrollbar.go).
	barDrag barDrag
	// ctrlHeld is a ctrl+click in progress: the release that ends it is
	// swallowed too, so it can neither fold an entry nor end a selection
	// (see mouse_open.go).
	ctrlHeld bool
	// openBrowser opens a URL on the desktop; nil is mcp.OpenBrowser.
	// Tests swap it.
	openBrowser func(string) error
	input       textarea.Model
	spinner     spinner.Model

	width, height int
	ready         bool
	verbose       bool
	// bgDark is the terminal background probed once at startup. auto and
	// adaptive themes follow it; /theme switching never re-probes.
	bgDark bool
	// background is that colour, for the surfaces mixed over it.
	background string
	// pinned is true while the transcript follows new output. The user
	// scrolling away from the bottom clears it; reaching the bottom again,
	// sending a prompt or starting a new session sets it. Resizing the
	// window never changes it, so a resize mid-stream does not yank a
	// reader who had scrolled up back to the tail.
	pinned      bool
	lastContent string // last transcript pushed into the viewport
	// flashPending is the one timer that ends the finished-tool flash.
	// It is a latch, not a count: a hundred calls returning in the same
	// second schedule one tick between them.
	flashPending bool

	// pastes holds the text behind each "[paste #N +M lines]" chip in the
	// input, in the order they were pasted.
	pastes []string
	// edits is the composer's undo and redo (see editundo.go).
	edits promptEdits
	// stash holds drafts put aside, oldest first (stash.go).
	stash []string
	// ambPaste is the last paste whose line breaks could be read two
	// ways (pasteAmbiguous): pasting it again at once flips the reading.
	ambPaste *ambiguousPaste
	// hist is the up/down recall of submitted prompts, loaded from and
	// appended to a file per working directory (see history.go).
	hist historyState
	// hsearch is the reverse history search while it is open (ctrl+r).
	hsearch *histSearch
	// shin is the field typing into a running command while it is open.
	shin *shellInputState
	// bangRunning registers the user's own !command while it runs, so
	// the shell-input key can type into it as into the model's.
	bangRunning *tool.Running
	// keys is which key runs which prompt action: the defaults with the
	// config file's keybindings applied. chord is the first key of a
	// two-key binding while the second is awaited.
	keys  *keymap.Map
	chord string
	// vim is the composer's vim mode, when it is on.
	vim vimState
	// runEditor runs the external editor, or a full-screen "!" command,
	// with the terminal handed over; nil is tea.ExecProcess. Tests run the
	// command directly.
	runEditor func(*exec.Cmd, tea.ExecCallback) tea.Cmd

	// turn is the running turn: whether there is one, how to stop it,
	// what it is doing, and what is waiting behind it.
	turn turnState
	// side is the open /side conversation, whose transcript is on screen
	// in place of the main one; nil outside one.
	side *sideState
	// openedAt is when this window opened. /stats used startedAt, which
	// is the turn clock: before the first turn it was the zero time and
	// the session was reported as up for 2562047h47m16.854775807s.
	openedAt       time.Time
	ai             aiWatch // --watch-ai (aiwatch.go)
	pending        *permissionMsg
	waitingPerms   []permissionMsg // prompts that arrived while another was up, in order
	rung           int             // the highlighted rung of the pending call's rule ladder
	denying        bool            // the input box is collecting a reason for a denial
	status         string
	callsSeen      int                      // the session's tool calls when the last turn ended
	lastTurn       string                   // cost summary of the last turn
	lastTurnTokens string                   // its token counts, said last
	lastVerdict    string                   // the last turn's verdict line
	ticks          int                      // tick count, for slow periodic checks
	lastUsage      llm.Usage                // the last turn's usage
	hint           hintsState               // the one-time hint engine and what it watches
	custom         map[string]prompt.Custom // user-defined slash commands
	clipboard      func() ([]byte, error)   // reads a PNG from the clipboard; swapped in tests
	copyText       func(string) error       // writes text to the clipboard; swapped in tests
	comp           completionState          // highlight in the completion menu
	indexWait      bool                     // a command is waiting for the @ file list
	skills         skillRowCache            // the menu's skill rows, as last read from disk
	goal           goalCache                // the status line's goal note, as last folded from the log
	fbar           *findBar                 // the find bar while it is open (ctrl+f, /find)
	findLast       string                   // the last query found, for a bare /find
	picker         *picker                  // open searchable list
	lastEsc        time.Time                // an esc on an idle, empty prompt: a second soon after opens /checkpoints
	connect        *connect                 // open provider/model dialog
	wiz            *wizard                  // open step dialog (/mcp add)
	ov             overlayState             // live panel over the transcript; empty kind is closed
	dv             diffViewState            // /diff view (diffview.go)
	settings       *settingsForm            // the /settings form; non-nil while its overlay is up
	traj           trajBrowse               // the trajectory overlay's own state: mode, filter, ordering
	planH          int                      // last reserved plan-strip height, so a rewrite relayouts
	connectGen     int
	quitting       bool
	branch         string
	// welcomeModel is the model the banner names, so a switch before the
	// first prompt is followed.
	welcomeModel string
	// waste is the status note about tokens paid for twice, drawn as a
	// warning while it stands.
	waste     string
	dirty     bool // uncommitted changes in the work tree (see checkDirty)
	dirtyBusy bool // a git status run is in flight
	statsBusy bool // a /stats history run is in flight
	// limit is the wait for a used-up plan window (see limitresume.go).
	limit limitState
	// sline is the user's status line command's output (see statusline.go).
	sline statusLine
	// quota is the current provider's plan or balance (see quota.go).
	quota quotaState
	// gutterOff is the hysteresis latch for the transcript margin: it
	// turns off below gutterCollapseWidth and stays off until the
	// terminal is at least gutterRestoreWidth, so resizing around 88
	// does not slam the margin on and off.
	gutterOff bool
	// notice is the one-shot line in the reserved row above the input.
	notice noticeState
	// term writes the escape sequences that let the terminal take part:
	// OSC 133 zones, desktop notifications, the window title.
	term *termIntegration
	// recap state: a recap in flight, the last key press (idle break
	// detection) and the history length the last auto recap covered.
	recapBusy   bool
	lastKey     time.Time
	recapAtMsgs int
	// sleptGoals are the goal ids the memory consolidation has already
	// read this session's record for, so it runs once per finished goal.
	sleptGoals map[string]bool
}

const (
	minInputLines = 1
	maxInputLines = 6

	defaultPlaceholder = "Ask for a change, a fix, or an explanation… · / for commands"

	// noticeFor is how long a one-shot footer notice stays visible.
	noticeFor = 3 * time.Second
)

func newModel(opts Options) *model {
	ta := textarea.New()
	ta.Placeholder = defaultPlaceholder
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.MaxHeight = maxInputLines
	ta.SetHeight(minInputLines)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter"))
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.BlurredStyle.CursorLine = lipgloss.NewStyle()
	ta.Focus()

	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
	if opts.Plain {
		sp.Spinner = plainSpinner
	}

	_, ansi := applyColorProfile(os.Getenv)
	// The terminal background is probed exactly once, here, before any
	// theme pins lipgloss to a mode: a live /theme switch to a single-mode
	// theme changes what lipgloss reports, so auto and adaptive themes must
	// remember the real answer rather than re-reading it (re-reading would
	// also talk to the terminal and eat keystrokes).
	bgDark := lipgloss.HasDarkBackground()
	background := terminalBackground()
	th, dark := resolveTheme(opts.Theme, opts.Themes, bgDark)
	lipgloss.SetHasDarkBackground(dark)
	st := newStyles(th, ansi)
	st.setSurfaces(background)
	styleInput(&ta, st)
	// The spinner is drawn in the theme's accent, as a /theme switch
	// sets it. It used to be given the default palette's accent before
	// the theme was known, so until the first switch every running tool
	// spun in the wrong colour — and on a sixteen-colour terminal in a
	// truecolor hex quantised to whatever slot was nearest.
	sp.Style = st.accent
	style := "light"
	if dark {
		style = "dark"
	}
	m := &model{
		opts:       opts,
		bgDark:     bgDark,
		background: background,
		pinned:     true,
		approver:   &tuiApprover{},
		asker:      &tuiAsker{},
		styles:     st,
		transcript: newTranscriptStyled(style, st),
		queue:      &eventQueue{},
		input:      ta,
		spinner:    sp,
		term:       newTermIntegration(),
	}
	m.bangRunning = &tool.Running{}
	if opts.Agent != nil {
		opts.Agent.LiveOutput = true
	}
	m.keys = keymap.Default()
	if opts.Config != nil {
		if opts.Config.KeyMap != nil {
			m.keys = opts.Config.KeyMap
		}
		m.vim.on = opts.Config.VimMode
	}
	m.input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys(singleKeys(m.keys.Keys(keymap.Newline))...))
	m.life, m.endLife = context.WithCancel(context.Background())
	if b, ok := prompt.GitBranch(opts.Cwd); ok {
		m.branch = b
		if b == "" {
			m.branch = "git"
		}
	}
	m.openedAt = time.Now()
	m.transcript.cwd = opts.Cwd
	m.clipboard = readClipboardImage
	m.copyText = writeClipboardText
	m.hist.expand = func(s string) string { return m.promptSafe(m.inflatePastes(s)) }
	if opts.Session != nil {
		m.hist.load(dirOf(opts.Session), opts.Cwd)
	}
	m.loadCustom()
	m.hint.engine = opts.Hints
	var firstRun string
	if opts.Resumed > 0 {
		m.transcript.banner(m.welcome(resumedLine(opts.Session.Meta.ID, opts.Resumed)))
		m.transcript.loadHistory(opts.Agent.Messages)
		m.noteInterrupted()
	} else {
		m.transcript.banner(m.welcome(""))
		// The first session in a directory janetcode has not seen gets
		// one specific line rather than a generic tip. The first session
		// only: it is recorded in the same per-project file the hints
		// use, because a line that says "this is a Go project" every
		// morning for a year is not orientation, it is noise, and a
		// project with no .janetcode directory of its own never grew one
		// to notice.
		if !m.hint.engine.Given(firstRunID) && !m.hint.engine.Silent() {
			if firstRun = m.firstRunLine(); firstRun != "" {
				m.transcript.tip(firstRun)
				m.hint.engine.MarkShown(firstRunID)
			}
		}
	}
	// The hints that are about the session's starting conditions — an
	// untrusted .mcp.json, a model nothing can price, a resumed session
	// whose history was already summarised — are evaluated here, once,
	// while the facts are in front of the user.
	if firstRun != "" && strings.Contains(firstRun, "/verify set") {
		// Already proposed, above; the rule that would propose it again
		// three turns from now is spent here.
		m.hint.engine.MarkSpent("verify-gate")
	}
	m.hint.state.Untrusted = opts.Untrusted
	m.hint.state.UnpricedModel = opts.UnpricedModel
	m.hint.state.ResumedAfterCompaction = opts.Resumed > 0 && resumedAfterCompaction(opts.Session)
	m.noteHint(nil)
	return m
}

// resumedAfterCompaction reports whether the session being reopened had
// already been summarised, which is why the model has a summary rather
// than the conversation.
func resumedAfterCompaction(sess *session.Session) bool {
	if sess == nil {
		return false
	}
	for _, e := range sess.Events() {
		if e.Type == session.TypeCompactSummary {
			return true
		}
	}
	return false
}

// welcome is the opening banner. A resumed conversation says so on its
// first line instead of announcing the version: the two used to stack, a
// banner saying hello with an information line under it explaining that
// the conversation had in fact been going for a while.
//
// The paragraph before the first blank line is what stays once the
// conversation starts (see bannerText); the rest helps with the first
// prompt, and gives way.
func (m *model) welcome(resumed string) string {
	m.welcomeModel = ""
	var sb strings.Builder
	unconnected := resumed == "" && m.opts.Agent.Settings().Provider == nil
	switch {
	case resumed != "":
		fmt.Fprintf(&sb, "%s · %s · ", m.opts.Version, resumed)
	case unconnected && m.opts.Plain:
		fmt.Fprintf(&sb, "%s · not connected yet · /connect picks a provider, or set ANTHROPIC_API_KEY or OPENAI_API_KEY and restart\n", m.opts.Version)
	default:
		fmt.Fprintf(&sb, "%s · ", m.opts.Version)
	}
	fmt.Fprintf(&sb, "working in %s", fitPath(shortPath(m.opts.Cwd), 60))
	if m.branch != "" {
		fmt.Fprintf(&sb, " on %s", m.branch)
	}
	sb.WriteString("\n")
	if unconnected && !m.opts.Plain {
		sb.WriteString(notConnected + ": /connect picks a provider · or set ANTHROPIC_API_KEY or OPENAI_API_KEY and restart\n")
	}
	// A new conversation says which model answers and what there is to
	// type. A reopened one is under way already, and plain mode is as it was.
	start := resumed == "" && !m.opts.Plain
	if start {
		sb.WriteString("\n" + m.firstSteps())
	}
	// One line of what to know first: what runs without asking, and the
	// three things a new user would not guess. The keys at a permission
	// prompt are on the prompt itself when it comes.
	switch modes := m.opts.Agent.Settings(); {
	case modes.AutoApprove:
		sb.WriteString("yolo: tools run without asking · esc cancels")
	case modes.AutoMode:
		sb.WriteString("auto: workspace edits and safe reads run, the rest asks")
	case modes.AutoEdits:
		sb.WriteString("edits go through, commands ask")
	default:
		sb.WriteString("edits and commands ask first")
	}
	undo := "/undo reverts"
	if start {
		undo = "/undo takes changes back"
	}
	sb.WriteString(" · " + undo + " · @file attaches · !cmd runs · /help")
	if m.opts.Plain {
		return strings.Replace(sb.String(), undo+" · @file attaches · !cmd runs", "@file attaches · !cmd runs · "+undo, 1)
	}
	return sb.String()
}

// notConnected starts the banner's line about connecting, which is drawn as
// a warning: nothing works before it.
const notConnected = "not connected yet"

// exampleMark starts an example in the banner.
const exampleMark = "› "

// firstSteps is the model that will answer and three things to type, fitted
// to whether the directory holds a project.
func (m *model) firstSteps() string {
	var sb strings.Builder
	try := "Try typing:"
	if m.opts.Agent.Settings().Provider == nil {
		try = "Once connected, try typing:"
	} else if name := m.opts.Agent.Settings().Model; name != "" {
		m.welcomeModel = name
		fmt.Fprintf(&sb, "model %s · /model changes it\n\n", name)
	}
	examples := []string{
		"explain what is in this folder",
		"write a short description of what is here",
		"make a small script that renames my photos by date",
	}
	p, ok := project.Detect(m.opts.Cwd)
	if ok || m.branch != "" {
		tests := "the tests"
		if p.Verify != "" {
			tests = p.Verify
		}
		examples = []string{
			"what does this project do, and where do I start?",
			"run " + tests + " and fix whatever fails",
			"add a test for something that has none",
		}
	}
	sb.WriteString(try + "\n")
	for _, e := range examples {
		sb.WriteString(exampleMark + e + "\n")
	}
	sb.WriteString("\n")
	return sb.String()
}

// resumedLine names a reopened session for the banner.
func resumedLine(id string, messages int) string {
	return fmt.Sprintf("resumed session %s · %s", id, textfmt.Plural(messages, "message"))
}

func (m *model) Init() tea.Cmd {
	if ag := m.opts.Agent; ag != nil && ag.Cron != nil {
		send := m.send
		// SetOnFire, not a field write: a resumed session arms its loops
		// before Init runs, so a one-second loop can be reading OnFire
		// from its timer goroutine while this assigns it.
		ag.Cron.SetOnNotice(func(text string) { send(cronNoticeMsg(text)) })
		ag.Cron.SetOnFire(func(id, prompt string) {
			send(cronFireMsg{id: id, prompt: prompt, isolated: ag.Cron.Isolated(id)})
		})
	}
	if ag := m.opts.Agent; ag != nil {
		ag.TaskTool().SetTeamNotice(m.team.add)
	}
	for _, n := range m.opts.Notes {
		m.transcript.info(n)
	}
	m.reportCwd()
	m.startMCP()
	if m.opts.WatchAI || (m.opts.Config != nil && m.opts.Config.WatchAI) {
		m.startWatchAI()
	}
	var ask tea.Cmd
	if m.opts.TrustGate.NeedsDecision(m.opts.Cwd) {
		ask = m.trustPicker()
	}
	return tea.Batch(textarea.Blink, m.spinner.Tick, tick(), tea.SetWindowTitle(m.windowTitle()), ask, m.checkUpdate(), m.checkDirty())
}

func tick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// View is the frame the terminal is sent. Everything on it that the
// interface did not write itself — tool output, the model's text, a
// file /open shows, a session title — can carry escape sequences, and
// the terminal would act on them: an OSC 52 in a file the model cat'ed
// wrote the user's clipboard, a CSI 2J cleared the screen. Headless mode
// has always stripped them on the way out; here the whole frame goes
// through the same filter, which keeps the colours the interface draws
// with and drops every sequence that changes the terminal's state. The
// one exception is the hyperlinks the interface put on URLs itself,
// which keepLink tells apart from any the text brought (see links.go).
func (m *model) View() string {
	if m.opts.Plain {
		return toPlain(dropCursorControls(textfmt.StripUnsafeANSI(m.view())))
	}
	return dropCursorControls(textfmt.StripUnsafeANSIKeeping(m.view(), keepLink))
}

// dropCursorControls removes what is left in a filtered frame that would
// still draw text somewhere other than where it was laid out: a carriage
// return, a backspace and the other C0 controls, and the bidi controls. A
// view that prints a command, a title or a status as it was given would
// otherwise send them to the terminal.
func dropCursorControls(frame string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' && r != 0x1b || r == 0x7f || textfmt.BidiControl(r) {
			return -1
		}
		return r
	}, frame)
}

// roomyDialog is the transcript height every dialog fits in whole.
const roomyDialog = 24

func (m *model) modalBody(mode uiMode, height int) string {
	switch mode {
	case modeAsk:
		return m.askView(height)
	case modeSecret:
		return m.secretView(height)
	case modeHold:
		return m.holdView(height)
	case modePicker:
		return m.pickerView(height)
	case modeConnect:
		return m.connectView(height)
	case modeWizard:
		return m.wizardView(height)
	}
	return m.overlayView(height)
}

func (m *model) view() string {
	if !m.ready {
		return "loading…"
	}
	if m.quitting {
		return ""
	}
	if m.mode() == modeDiff {
		return m.diffViewScreen()
	}
	if mode := m.mode(); mode.modal() {
		// A modal is the input: give it the body plus the reserved
		// footer so a short terminal still has room for the highlight.
		// Which one is drawn is mode()'s answer, not a second switch of
		// its own: the two used to rank overlay and picker differently,
		// so with both up the picker was on screen and the overlay was
		// taking the keys.
		bodyH := max(m.height-2, 3) // header, status
		// With room for it the box goes over the transcript alone and the
		// status line and the input stay in their places: they used to swap,
		// and the bottom of the screen jumped with every dialog.
		if over := m.viewport.Height; mode != modeAsk && over >= roomyDialog && !m.opts.Plain && lipgloss.ColorProfile() != termenv.Ascii {
			if body := m.modalBody(mode, over); isBox(strings.Split(body, "\n")) {
				return lipgloss.JoinVertical(lipgloss.Left, m.headerView(), m.behindDialog(body), m.statusView(), m.quietly(m.footerView()))
			}
		}
		body := m.modalBody(mode, bodyH)
		// A question keeps the reply it is about in full colour above it
		// (see askPlace).
		if mode != modeAsk {
			body = m.behindDialog(body)
		}
		return lipgloss.JoinVertical(lipgloss.Left, m.headerView(), body, m.statusView())
	}
	parts := []string{m.headerView()}
	if p := m.planView(); p != "" {
		parts = append(parts, p)
	}
	parts = append(parts, m.viewport.View(), m.statusView(), m.footerView())
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}
