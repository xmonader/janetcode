package tui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/slash"
)

// briefHelpText is plain /help: the keys that matter from the first
// prompt, the everyday commands, and where the rest are.
func (m *model) briefHelpText() string {
	var sb strings.Builder
	sb.WriteString(i18n.T("keys") + "\n")
	k := m.keyLabel
	helpLine(&sb,
		keyed(k(keymap.Submit), i18n.T("%s send")),
		keyed(k(keymap.Newline), i18n.T("%s newline")),
		keyed(k(keymap.Cancel), i18n.T("%s cancel the turn")),
		keyed(k(keymap.Quit), i18n.T("%s quit")))
	sb.WriteString("  " + i18n.T("@path attaches a file · !command runs it and shares the output") + "\n")
	helpLine(&sb, keyed(k(keymap.ModeCycle), i18n.T("%s changes what asks first")))
	sb.WriteString("  " + i18n.T("permission prompt: y allow · a this session · n deny · c cancel") + "\n")
	sb.WriteString("\n" + i18n.T("commands") + "\n")
	for _, e := range slash.Everyday {
		fmt.Fprintf(&sb, "  %-13s %s\n", e.Name, i18n.T(e.Short))
	}
	builtin := map[string]bool{}
	for _, c := range commands {
		builtin[c.name] = true
	}
	var own []string
	for _, c := range m.allCommands() {
		if !builtin[c.name] {
			own = append(own, c.name)
		}
	}
	if len(own) > 0 {
		sb.WriteString("\n" + i18n.T("yours") + "\n")
		sb.WriteString(wrapAtDots("  "+strings.Join(own, " · "), 76, "  "))
		sb.WriteString("\n")
	}
	fmt.Fprintf(&sb, "\n/help all        %s\n/help <question> %s", i18n.Tf("every key and all %d commands", len(m.allCommands())), i18n.T("what does what, e.g. /help undo a change"))
	return sb.String()
}

func (m *model) helpText() string {
	var sb strings.Builder
	sb.WriteString(i18n.T("keys") + "\n")
	// Every key named here is the one bound in this session: with the
	// keybindings moved, the sheet used to send people to the defaults.
	// An action with no key is left out rather than called "unbound".
	k, every := m.keyLabel, m.keyNames
	helpLine(&sb,
		keyed(every(keymap.Submit), "%s send"),
		keyed(every(keymap.Newline), "%s newline"),
		keyed(m.keyPair(keymap.HistoryPrev, keymap.HistoryNext), "%s recall prompts, or move in an open menu"),
		keyed(m.keyPair(keymap.Complete, keymap.Submit), "%s accept a menu row"))
	sb.WriteString("  shift+enter breaks the line too once the terminal is set to send it (manual: Shift+Enter)\n")
	helpLine(&sb, "/command names match on their letters in order (/rsm finds /resume)",
		keyed(k(keymap.Complete), "%s completes the argument of "+completedCommands()))
	escEsc := ""
	if e := k(keymap.Cancel); e != "" {
		escEsc = e + " " + e
	}
	helpLine(&sb,
		keyed(k(keymap.Cancel), "%s cancel the turn (or clear the input)"),
		keyed(escEsc, "%s on an empty prompt lists your earlier prompts, to edit and resend one"),
		keyed(k(keymap.Interrupt), "%s cancel, or when idle twice to quit"),
		keyed(k(keymap.Quit), "%s quit"))
	scroll := "mouse wheel scroll"
	if p := m.keyPair(keymap.PageUp, keymap.PageDown); p != "" {
		scroll = p + " or " + scroll
	}
	helpLine(&sb, scroll,
		keyed(k(keymap.Find), "%s or /find finds text in the transcript"),
		keyed(m.keyPair(keymap.PromptPrev, keymap.PromptNext), "%s jumps to the previous or next prompt"),
		keyed(k(keymap.Expand), "%s expand the last turn (again folds it)"),
		"click a tool line or a thought to fold or unfold it",
		"control+click opens a URL in the browser, or a file:line in $EDITOR",
		"click a menu or dialog row to highlight it, again to choose it; click a key of an approval prompt to answer",
		"/verbose does the whole transcript",
		keyed(k(keymap.Redraw), "%s redraw"))
	helpLine(&sb, keyed(k(keymap.Background), "%s moves a command running in the foreground to the background: it becomes a job and keeps running, and the turn goes on"))
	helpLine(&sb, keyed(k(keymap.ShellInput), "%s types a line into the running command, or the newest job taking input: tab hides it for a password, and the line is never saved or shown"))
	helpLine(&sb, "typing while the model works queues the message; it is sent when the turn ends",
		keyed(k(keymap.Steer), "%s hands it to the running turn instead"),
		keyed(k(keymap.HistoryPrev), "%s takes the last queued one back"),
		"/queue edits, deletes, reorders or sends any of them",
		keyed(k(keymap.Cancel), "%s cancels and gives them all back"))
	helpLine(&sb,
		keyed(k(keymap.UndoInput), "%s undoes typing in the prompt (ctrl+- and ctrl+/ too)"),
		keyed(k(keymap.RedoInput), "%s redoes"))
	helpLine(&sb, keyed(k(keymap.Stash), "%s stashes the draft, and on an empty prompt brings it back"), "/stash lists the stashed drafts")
	helpLine(&sb, "@path attaches a file, image or directory listing to the prompt",
		keyed(k(keymap.Complete), "%s completes the path"),
		keyed(k(keymap.PasteImage), "%s pastes a clipboard image"))
	sb.WriteString("  !command runs a shell command here and shares its output with the model\n")
	sb.WriteString("  !!command runs it for you alone: nothing is added to the conversation\n")
	sb.WriteString("  !vim, !git rebase -i, !htop and the like get the whole terminal; !-i <command> gives it to any other\n")
	helpLine(&sb,
		keyed(every(keymap.ModeCycle), "%s cycles ask → plan → auto → yolo"),
		keyed(every(keymap.Effort), "%s cycles how hard the model thinks (/effort)"),
		keyed(every(keymap.NextFavorite), "%s switches to the next favorite model (/model fav marks one)"),
		keyed(every(keymap.Agents), "%s opens the subagents overlay (/agents)"))
	helpLine(&sb,
		keyed(every(keymap.HistorySearch), "%s searches the prompt history as you type"),
		keyed(every(keymap.ExternalEditor), "%s writes the prompt in $VISUAL/$EDITOR; what you save becomes the prompt"),
		"/vim edits the prompt the vim way",
		"/help keys lists every key and its action (the keybindings config key moves them)")
	sb.WriteString(i18n.T("permission prompt: y allow once · a allow this tool for the session · r save a rule so matching calls never ask again · n deny (then type why, or enter to skip) · esc deny · c cancel the whole turn") + "\n")
	sb.WriteString(i18n.T("↑↓ and enter choose at a permission prompt too") + "\n")
	sb.WriteString(i18n.T("e at an edit_file or write_file prompt opens the file as the call would leave it in $VISUAL/$EDITOR; approving then writes what you saved") + "\n")
	all := m.allCommands()
	byName := map[string]command{}
	for _, c := range all {
		byName[c.name] = c
	}
	width := m.width
	if width < 40 {
		width = 80
	}
	const col = 22
	descStyle := lipgloss.NewStyle().Width(width - col - 2)
	seen := map[string]bool{}
	// A heading printed hard against the previous group's last command
	// read as that command's second line: "/lsp  language servers and
	// the diagnostics they reported" followed by "diagnostics".
	writeGroup := func(title string, names []string) {
		sb.WriteString("\n" + i18n.T(title) + "\n")
		for _, n := range names {
			c, ok := byName[n]
			if !ok {
				continue
			}
			seen[n] = true
			// A description the catalogue has (the everyday group's) is
			// shown in the interface's language; the rest stay English.
			desc := strings.ReplaceAll(descStyle.Render(m.commandDesc(c, true)), "\n", "\n"+strings.Repeat(" ", col))
			if len(c.name) > 10 || len(c.args) > 8 {
				// Too wide for the columns: the description starts on
				// its own line rather than wrapping from wherever the
				// arguments ended.
				fmt.Fprintf(&sb, "  %s %s\n%s%s\n", c.name, c.args, strings.Repeat(" ", col), desc)
				continue
			}
			fmt.Fprintf(&sb, "  %-10s %-8s %s\n", c.name, c.args, desc)
		}
	}
	for _, g := range helpGroups {
		writeGroup(g.title, g.names)
	}
	var rest []string
	for _, c := range all {
		if !seen[c.name] {
			rest = append(rest, c.name)
		}
	}
	if len(rest) > 0 {
		writeGroup("custom commands and skills", rest)
	}
	sb.WriteString("\ncustom commands: drop prompt templates in .janetcode/commands/<name>.md (or the config dir); $ARGUMENTS is replaced")
	return sb.String()
}

// helpGroups orders /help by how often a command is reached for; the
// table itself stays in the order the code grew.
var helpGroups = []struct {
	title string
	names []string
}{
	{"everyday", []string{"/help", "/connect", "/model", "/effort", "/context-window", "/yolo", "/afk", "/auto", "/edits", "/undo", "/redo", "/compact", "/compact-fast", "/clear", "/resume", "/settle", "/quit", "/recover", "/retry"}},
	{"reviewing the work", []string{"/open", "/diff", "/changes", "/tour", "/blame", "/find", "/verbose", "/export", "/usage", "/status", "/stats", "/perf", "/context", "/review", "/security-review", "/commit", "/pr", "/pr-comments", "/issue", "/checkpoints"}},
	{"steering the session", []string{"/plan", "/readonly", "/goal", "/todos", "/queue", "/pause", "/pin", "/unpin", "/fork", "/share", "/title", "/history", "/stash", "/feedback", "/agents", "/team", "/personas", "/jobs", "/cd", "/worktree", "/ssh", "/docker", "/sandbox", "/loop", "/add-dir", "/admit", "/attach", "/btw", "/side", "/recap", "/import-claude", "/vim", "/copy", "/budget", "/routing", "/theme", "/config", "/settings", "/doctor", "/dryrun", "/voice"}},
	{"the project", []string{"/init", "/memory", "/remember", "/forget", "/dream", "/flush", "/sleep", "/skills", "/curator", "/verify", "/accept", "/rules", "/eval", "/recipe", "/proof", "/permissions", "/hooks", "/mcp", "/cua", "/lsp", "/trust", "/egress", "/plugin"}},
	{"diagnostics", []string{"/why", "/inspect", "/trajectory", "/reload", "/hints", "/features", "/jev"}},
}

// keysHelpText is /help keys: every prompt action with the keys it has
// in this session — the defaults with the config's keybindings applied —
// so the sheet is right for the person reading it, not for the defaults.
func (m *model) keysHelpText() string {
	var sb strings.Builder
	sb.WriteString("keys at the prompt · the keybindings config key moves any action: {\"keybindings\": {\"effort\": \"f2\"}}\n")
	for _, d := range keymap.Defs {
		fmt.Fprintf(&sb, "  %-16s %-22s %s\n", d.Action, m.keys.Label(d.Action), d.Help)
	}
	if changed := m.keys.Changed(); len(changed) > 0 {
		names := make([]string, len(changed))
		for i, a := range changed {
			names[i] = string(a)
		}
		sb.WriteString("  yours: " + strings.Join(names, ", ") + " (moved from the defaults by your config)\n")
	}
	sb.WriteString("permission prompt: y allow once · a this session · r save a rule · e edit the change first · n deny · esc deny · c cancel the turn · ↑↓ and enter choose too\n")
	sb.WriteString("reverse search (" + m.keys.Label(keymap.HistorySearch) + "): type to narrow (fuzzy) · again for an older match · enter keeps it · esc puts back what you had\n")
	sb.WriteString("vim mode (/vim, vim_mode): esc normal · h j k l w b e 0 ^ $ gg G move · x dd dw cw ciw diw D C p u edit · i a I A o O insert")
	return sb.String()
}

// completedCommands names the commands whose argument tab completes, from
// the table itself: a hand-kept list here had fallen five behind.
func completedCommands() string {
	names := make([]string, 0, len(argCompleters))
	for n := range argCompleters {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// keyNames is every key bound to an action, "" when there is none.
func (m *model) keyNames(a keymap.Action) string {
	keys := m.keys.Keys(a)
	for i, key := range keys {
		keys[i] = i18n.KeyLabel(key)
	}
	return strings.Join(keys, " / ")
}

// keyLabel is the first key bound to an action as the locale names it,
// "" when there is none.
func (m *model) keyLabel(a keymap.Action) string { return i18n.KeyLabel(m.keys.First(a)) }

// keyPair names the first keys of two actions as "up/down", or the one
// that is bound, or "" when neither is.
func (m *model) keyPair(a, b keymap.Action) string {
	ka, kb := m.keyLabel(a), m.keyLabel(b)
	switch {
	case ka != "" && kb != "":
		return ka + "/" + kb
	case ka != "":
		return ka
	}
	return kb
}

// keyed fills a "%s does this" phrase with a key, or is "" when the key
// is: a phrase about an action with no key would send the reader looking
// for one.
func keyed(key, phrase string) string {
	if key == "" {
		return ""
	}
	return fmt.Sprintf(phrase, key)
}

// joinKept joins the parts that are not empty: status lines built from
// keyed phrases drop the clause of an unbound action.
func joinKept(sep string, parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// helpLine writes one indented line of the parts that are left, joined by
// dots, and nothing when none are.
func helpLine(sb *strings.Builder, parts ...string) {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	if len(kept) > 0 {
		sb.WriteString("  " + strings.Join(kept, " · ") + "\n")
	}
}

// helpKeys are the default keys the command table's descriptions name,
// which /help rewrites to the keys this session has. drop is the English
// clause that goes when the action has no key at all; a translation
// without it says "unbound" in the key's place instead.
var helpKeys = []struct {
	cmd, key string
	action   keymap.Action
}{
	{"/effort", "alt+e", keymap.Effort},
	{"/verbose", "ctrl+o", keymap.Expand},
	{"/checkpoints", "esc esc", keymap.Cancel},
	{"/copy", "alt+y", keymap.CopyCode},
	{"/stash", "alt+z", keymap.Stash},
}

// commandDesc is a command's description with its key clause: the clause
// names the key bound to its action, in the locale's words, and is left
// out whole when the action has no key. translate gives the active
// locale's text, as /help all does; the command menu is English.
func (m *model) commandDesc(c command, translate bool) string {
	help, clause := c.help, c.keyHelp
	if translate {
		help, clause = i18n.T(help), i18n.T(clause)
	}
	if clause == "" {
		return help
	}
	for _, hk := range helpKeys {
		if hk.cmd != c.name {
			continue
		}
		bound := m.keys.First(hk.action)
		if bound == "" {
			return help
		}
		label := i18n.KeyLabel(bound)
		if hk.key == "esc esc" {
			label += " " + label
		}
		re := regexp.MustCompile(`(^|[\s(;])` + regexp.QuoteMeta(hk.key) + `($|[\s),.;:])`)
		clause = re.ReplaceAllString(clause, "${1}"+strings.ReplaceAll(label, "$", "$$")+"${2}")
	}
	return help + clause
}
