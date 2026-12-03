package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/mcp"
)

// ctrl+click opens what is under the pointer. The interface captures the
// mouse, so a terminal that would open a URL on its own ctrl+click (from
// the OSC 8 link, or by spotting the URL itself) hands the click to the
// program instead in most setups; this is the program doing what the
// terminal would have. A file reference the model wrote, main.go:42,
// opens in $EDITOR at that line, but only a file that exists inside the
// workspace: a click is not a way to open whatever path a model or a
// file it read happened to print.

// openedMsg is an opener having finished: the browser handed the URL
// over, or the editor exited.
type openedMsg struct {
	what string
	err  error
}

// ctrlMouse takes a ctrl+click and the rest of its gesture, reporting
// whether it used the event. The release is matched by ctrlHeld rather
// than by its own ctrl flag: ctrl let go before the button would
// otherwise turn the release into a plain click that folds the entry.
func (m *model) ctrlMouse(msg tea.MouseMsg) (tea.Cmd, bool) {
	switch {
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft && msg.Ctrl:
		m.ctrlHeld = true
		m.drag = drag{}
		return m.ctrlClick(msg.X, msg.Y), true
	case m.ctrlHeld && msg.Action == tea.MouseActionMotion:
		return nil, true
	case m.ctrlHeld && msg.Action == tea.MouseActionRelease:
		m.ctrlHeld = false
		return nil, true
	}
	return nil, false
}

// ctrlClick opens the URL or the file reference at screen cell (x, y) of
// the transcript.
func (m *model) ctrlClick(x, y int) tea.Cmd {
	c, ok := m.transcriptCell(x, y, false)
	if !ok {
		return nil
	}
	for _, sp := range m.lineLinks(c.line) {
		if c.col >= sp.from && c.col < sp.to {
			return m.openURL(sp.url)
		}
	}
	path, line, ok := m.fileRef(tokenAt(ansi.Strip(m.viewport.lines[c.line]), c.col))
	if !ok {
		m.status = "nothing to open there · ctrl+click opens a URL, or a file:line inside the workspace"
		m.refresh(false)
		return nil
	}
	return m.openInEditor(path, line)
}

// tokenAt is the run of non-space text at display column col of a plain
// line, "" on a space or past the end.
func tokenAt(s string, col int) string {
	at, w := -1, 0
	for i, r := range s {
		rw := ansi.StringWidth(string(r))
		if col >= w && col < w+max(rw, 1) {
			at = i
			break
		}
		w += rw
	}
	if at < 0 || s[at] == ' ' {
		return ""
	}
	from := strings.LastIndexByte(s[:at], ' ') + 1
	to := len(s)
	if j := strings.IndexByte(s[at:], ' '); j >= 0 {
		to = at + j
	}
	return s[from:to]
}

// fileRefRe is path:line, with an optional :column after it.
var fileRefRe = regexp.MustCompile(`^(.+?):([0-9]+)(?::[0-9]+)?$`)

// fileRef reads a token as a reference to a file inside the workspace:
// the absolute path and the line ("" for none). The file has to exist and
// stay inside the workspace once its symlinks are followed.
func (m *model) fileRef(tok string) (path, line string, ok bool) {
	tok = strings.Trim(tok, "`'\"()[]{}<>,;")
	tok = strings.TrimRight(tok, ".:")
	if tok == "" {
		return "", "", false
	}
	path = tok
	if mm := fileRefRe.FindStringSubmatch(tok); mm != nil {
		path, line = mm[1], mm[2]
		if n, err := strconv.Atoi(line); err != nil || n < 1 {
			line = ""
		}
	}
	root := m.opts.Cwd
	if root == "" {
		return "", "", false
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	abs = filepath.Clean(abs)
	if !inside(root, abs) {
		return "", "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	if !inside(realRoot, real) {
		return "", "", false
	}
	if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
		return "", "", false
	}
	return abs, line, true
}

// inside reports whether path is root or below it.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// openURL hands a URL to the desktop's browser.
func (m *model) openURL(u string) tea.Cmd {
	open := m.openBrowser
	if open == nil {
		open = mcp.OpenBrowser
	}
	m.status = "opening " + u
	m.refresh(false)
	return func() tea.Msg { return openedMsg{what: u, err: open(u)} }
}

// openInEditor opens path in $VISUAL/$EDITOR at line, with the terminal
// handed over as the external-editor key does.
func (m *model) openInEditor(path, line string) tea.Cmd {
	argv := editorCommand(os.Getenv)
	argv = append(argv, editorArgs(argv[0], path, line)...)
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir = m.opts.Cwd
	run := m.runEditor
	if run == nil {
		run = tea.ExecProcess
	}
	what := displayRel(m.opts.Cwd, path)
	return run(c, func(err error) tea.Msg { return openedMsg{what: what, err: err} })
}

// editorArgs is how an editor is told to open path at line. The +N most
// terminal editors take (vi, vim, nvim, emacs, nano, micro) is a file
// name to the GUI ones, which want path:line, VS Code and its forks
// behind -g.
func editorArgs(editor, path, line string) []string {
	if line == "" {
		return []string{path}
	}
	switch strings.TrimSuffix(filepath.Base(editor), ".exe") {
	case "code", "code-insiders", "codium", "cursor", "windsurf":
		return []string{"-g", path + ":" + line}
	case "subl", "zed", "hx", "helix":
		return []string{path + ":" + line}
	}
	return []string{"+" + line, path}
}

// displayRel names a file relative to the workspace when it lies inside.
func displayRel(root, path string) string {
	if !inside(root, path) {
		return path
	}
	rel, _ := filepath.Rel(root, path)
	return rel
}

// opened reports an opener that failed; a success needs no word.
func (m *model) opened(msg openedMsg) {
	if msg.err == nil {
		return
	}
	m.status = "could not open " + msg.what + ": " + msg.err.Error()
	m.refresh(false)
}
