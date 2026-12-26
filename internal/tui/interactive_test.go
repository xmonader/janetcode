package tui

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestFullScreenCommandsAreRecognised(t *testing.T) {
	for line, want := range map[string]bool{
		"vim x.go":                        true,
		"/usr/bin/nvim":                   true,
		"EDITOR=vi sudo vim /etc/hosts":   true,
		"htop":                            true,
		"less README.md":                  true,
		"man git":                         true,
		"git rebase -i HEAD~3":            true,
		"git -C sub rebase --interactive": true,
		"git add -p":                      true,
		"git commit":                      true,
		"git commit -a":                   true,
		"git commit -am wip":              false,
		"git commit --no-edit --amend":    false,
		"git commit -F msg.txt":           false,
		"git rebase main":                 false,
		"git log":                         false,
		"top -b -n1":                      false,
		"vim --version":                   false,
		"man ls | head":                   false,
		"less x > y":                      false,
		"vim x && make":                   false,
		"echo vim":                        false,
		"go test ./...":                   false,
		"":                                false,
	} {
		if got := fullScreen(line); got != want {
			t.Errorf("fullScreen(%q) = %v, want %v", line, got, want)
		}
	}
}

func handOver(h *harness, ran *[]string) {
	h.m.runEditor = func(c *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
		*ran = append(*ran, c.Args[len(c.Args)-1])
		return func() tea.Msg { return fn(c.Run()) }
	}
}

func TestBangHandsTheTerminalOver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command text is encoded for PowerShell")
	}
	h := newHarness(t)
	var ran []string
	handOver(h, &ran)

	h.typed("!-i exit 3")
	h.updateCmd(tea.KeyMsg{Type: tea.KeyEnter})
	if len(ran) != 1 || ran[0] != "exit 3" {
		t.Fatalf("ran = %q, status %q", ran, h.m.status)
	}
	msgs := fmt.Sprint(h.m.opts.Agent.MessagesSnapshot())
	for _, want := range []string{"exit 3", "[exit code 3]", "output not captured"} {
		if !strings.Contains(msgs, want) {
			t.Errorf("conversation lacks %q: %s", want, msgs)
		}
	}
	if view := plain(h.m.View()); !strings.Contains(view, "exit code 3") {
		t.Errorf("card lacks the exit code:\n%s", view)
	}

	before := len(h.m.opts.Agent.MessagesSnapshot())
	h.typed("!!-i echo mine")
	h.updateCmd(tea.KeyMsg{Type: tea.KeyEnter})
	if len(ran) != 2 || len(h.m.opts.Agent.MessagesSnapshot()) != before || !strings.Contains(h.m.status, present.NotShared) {
		t.Fatalf("private hand-over: ran %q, status %q", ran, h.m.status)
	}
}

// A host that only says it is somewhere else.
type farHost struct{ tool.Host }

func (farHost) Kind() string  { return "ssh" }
func (farHost) Label() string { return "me@far:/p" }
func (farHost) Root() string  { return "/p" }

func TestBangWillNotHandOverARemoteOrSandboxedSession(t *testing.T) {
	for name, away := range map[string]func(*harness){
		"sandbox is on": func(h *harness) {
			sb := &shell.Sandbox{}
			if err := sb.Enable(); err != nil {
				h.t.Skip("no sandbox backend here: " + err.Error())
			}
			h.m.opts.Agent.Sandbox = sb
		},
		"/ssh is on": func(h *harness) {
			ws := tool.NewLocal(h.m.opts.Cwd)
			ws.Set(farHost{})
			h.m.opts.Workspace = ws
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			var ran []string
			handOver(h, &ran)
			away(h)
			h.typed("!vim x")
			h.enter()
			if len(ran) != 0 || !strings.Contains(plain(h.m.View()), name) {
				t.Errorf("ran = %q\n%s", ran, plain(h.m.View()))
			}
		})
	}
}
