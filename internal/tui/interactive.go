package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/shell"
)

// Some commands want the whole terminal: an editor, a pager, a monitor,
// git rebase -i. Run like any other "!" command they get no terminal and
// hang or print escape codes into a card, so the terminal is handed to
// them instead. Nothing they draw is captured; the model is told only
// that the command ran and how it exited.

// ttyPrefix hands the terminal to a command the list below does not
// know: "!-i ./menu.sh". No command is named "-i", so it cannot shadow
// one.
const ttyPrefix = "-i "

type interactiveDoneMsg struct {
	call agent.ToolCall
	cmd  string
	err  error
}

var envAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// fullScreen reports a command line that is one of the known full-screen
// programs. It is deliberately narrow: anything piped, redirected or
// chained is left to run captured, and "!-i" covers the rest.
func fullScreen(cmdline string) bool {
	if strings.ContainsAny(cmdline, "|&;<>\n`") || strings.Contains(cmdline, "$(") {
		return false
	}
	f := strings.Fields(cmdline)
	for len(f) > 0 && (envAssignRe.MatchString(f[0]) || f[0] == "sudo") {
		f = f[1:]
	}
	if len(f) == 0 {
		return false
	}
	name, args := strings.TrimSuffix(path.Base(f[0]), ".exe"), f[1:]
	has := func(want ...string) bool {
		for _, a := range args {
			for _, w := range want {
				if a == w {
					return true
				}
			}
		}
		return false
	}
	if has("--help", "--version") {
		return false
	}
	switch name {
	case "vim", "vi", "nvim":
		return !has("-es", "-Es", "--headless")
	case "emacs":
		return !has("--batch", "-batch")
	case "nano", "micro", "helix", "hx", "kak", "less", "more", "man",
		"htop", "btop", "tig", "lazygit", "lazydocker", "mc", "ranger", "nnn", "ncdu", "k9s":
		return true
	case "top":
		return !has("-b", "--batch")
	case "git":
		return gitNeedsTerminal(args)
	}
	return false
}

// gitNeedsTerminal reports the git commands that open an editor or ask
// hunk by hunk.
func gitNeedsTerminal(args []string) bool {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		// -C and -c take a value of their own.
		n := 1
		if args[0] == "-C" || args[0] == "-c" {
			n = 2
		}
		args = args[min(n, len(args)):]
	}
	if len(args) == 0 {
		return false
	}
	sub, rest := args[0], args[1:]
	flag := func(long string, short byte) bool {
		for _, a := range rest {
			if a == long || strings.HasPrefix(a, long+"=") {
				return true
			}
			// A short flag may be bundled: -am, -pv.
			if len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.IndexByte(a[1:], short) >= 0 {
				return true
			}
		}
		return false
	}
	switch sub {
	case "rebase":
		return flag("--interactive", 'i')
	case "add":
		return flag("--interactive", 'i') || flag("--patch", 'p')
	case "checkout", "restore", "reset", "stash":
		return flag("--patch", 'p')
	case "commit":
		// Without a message from somewhere, git opens the editor.
		return !flag("--message", 'm') && !flag("--file", 'F') && !flag("--reuse-message", 'C') &&
			!flag("--no-edit", 'm') && !flag("--dry-run", 'm') && !flag("--fixup", 'm')
	case "mergetool", "difftool":
		return true
	}
	return false
}

// terminalRefusal says why this session cannot hand the terminal to a
// command, or "". The program would run on this machine with nothing
// around it, which is not where /ssh, /docker and /sandbox say commands
// run.
func (m *model) terminalRefusal() string {
	if ws := m.opts.Workspace; ws != nil && !ws.Local() {
		return fmt.Sprintf("/%s is on (/%s off returns here)", ws.Kind(), ws.Kind())
	}
	if ag := m.opts.Agent; ag != nil && ag.Sandbox.Enabled() {
		return "the sandbox is on (/sandbox off)"
	}
	return ""
}

// handTerminal runs c with the terminal handed over to it. bubbletea turns
// the mouse off to do that and does not turn it back on, which left the
// wheel and clicks dead after every visit to an editor.
func (m *model) handTerminal(c *exec.Cmd, done tea.ExecCallback) tea.Cmd {
	if m.runEditor != nil {
		return m.runEditor(c, done)
	}
	return tea.Sequence(tea.ExecProcess(c, done), tea.EnableMouseCellMotion)
}

// interactive hands the terminal to cmdline and takes it back when the
// program exits.
func (m *model) interactive(cmdline string, private bool) tea.Cmd {
	if why := m.terminalRefusal(); why != "" {
		m.transcript.errorf("%s needs the whole terminal, which only a plain local session can give: %s", sanitize(cmdline), why)
		m.refresh(false)
		return nil
	}
	call := shellCall(cmdline, private)
	m.transcript.apply(agent.Event{Kind: agent.EvToolRun, Call: &call})
	c := shell.Command(context.Background(), cmdline)
	c.Dir = m.opts.Cwd
	m.repin()
	m.refresh(false)
	return m.handTerminal(c, func(err error) tea.Msg { return interactiveDoneMsg{call: call, cmd: cmdline, err: err} })
}

func (m *model) finishInteractive(msg interactiveDoneMsg) tea.Cmd {
	code, failed := 0, ""
	var exit *exec.ExitError
	switch {
	case errors.As(msg.err, &exit):
		// -1 is a signal; the error says which.
		if code = exit.ExitCode(); code < 0 {
			failed = msg.err.Error()
		}
	case msg.err != nil:
		code, failed = -1, "could not run: "+msg.err.Error()
	}
	if failed == "" {
		failed = fmt.Sprintf("exit code %d", code)
	}
	m.transcript.apply(agent.Event{Kind: agent.EvToolResult, Call: &msg.call, IsError: msg.err != nil,
		Output: "ran in your terminal, output not captured · " + failed})
	if present.PrivateShell(msg.call.ID) {
		m.status = failed + " · " + present.NotShared
	} else {
		m.opts.Agent.AddContext(fmt.Sprintf("I ran this command myself in %s, in my terminal (output not captured):\n$ %s\n[%s]", m.opts.Cwd, msg.cmd, failed))
		m.status = failed + " · the model is told only that it ran"
	}
	m.refresh(false)
	// The program may have renamed the window.
	return tea.Batch(tea.SetWindowTitle(m.windowTitle()), m.checkDirty())
}
