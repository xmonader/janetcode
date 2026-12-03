//go:build linux

package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/tool"
)

var altI = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}, Alt: true}

// runForeground starts command as the model's foreground bash call,
// registered with the window's Running, and waits until it is.
func runForeground(t *testing.T, h *harness, command string) <-chan string {
	t.Helper()
	run := &tool.Running{}
	h.m.opts.Running = run
	ch := make(chan string, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"command": command, "timeout_ms": 20000})
		out, err := tool.Bash{Root: t.TempDir(), Running: run}.Run(context.Background(), raw)
		if err != nil {
			out = "error: " + err.Error()
		}
		ch <- out
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(run.List()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the command never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ch
}

func result(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(20 * time.Second):
		t.Fatal("the command never finished")
		return ""
	}
}

// The key opens a field in the composer's place; a hidden line typed
// there reaches the command's read, and is nowhere on screen, in the
// history or in the status afterwards.
func TestShellInputSendsAHiddenLine(t *testing.T) {
	h := newHarness(t)
	ch := runForeground(t, h, `sleep 1.5; read -r x; echo "got:$x"`)
	h.m.turn.running, h.m.turn.startedAt = true, time.Now()
	if v := plain(h.m.View()); !strings.Contains(v, "alt+i types into it") {
		t.Fatalf("the status does not offer the key while a command runs:\n%s", v)
	}
	h.update(altI)
	if h.m.mode() != modeShell {
		t.Fatalf("mode = %s, want shell", h.m.mode())
	}
	h.keys("hunter2")
	v := plain(h.m.View())
	if strings.Contains(v, "hunter2") {
		t.Fatalf("a hidden line is on screen:\n%s", v)
	}
	if !strings.Contains(v, "type into `sleep 1.5") || !strings.Contains(v, "tab shows it") {
		t.Fatalf("the field does not say where the line goes:\n%s", v)
	}
	h.enter()
	if h.m.mode() != modePrompt {
		t.Fatalf("mode after enter = %s", h.m.mode())
	}
	if !strings.Contains(h.m.status, "(input sent to") {
		t.Fatalf("status = %q", h.m.status)
	}
	if out := result(t, ch); !strings.Contains(out, "got:hunter2") {
		t.Fatalf("the command read %q", out)
	}
	h.m.turn.running = false
	v = plain(h.m.View())
	for _, where := range []string{v, h.m.status, h.m.input.Value(), fmt.Sprint(h.m.hist.entries)} {
		if strings.Contains(where, "hunter2") {
			t.Fatalf("the line was kept: %q", where)
		}
	}
}

// Shown, the line echoes as typed; esc closes without sending, and the
// command gets the EOF it always got.
func TestShellInputEscSendsNothing(t *testing.T) {
	h := newHarness(t)
	ch := runForeground(t, h, `sleep 1; read -r x; echo "got:[$x]"`)
	h.update(altI)
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	h.keys("yes")
	if v := plain(h.m.View()); !strings.Contains(v, "yes") || !strings.Contains(v, "tab hides it") {
		t.Fatalf("a shown line is not on screen:\n%s", v)
	}
	// A narrow window still fits the field and its notice.
	h.update(tea.WindowSizeMsg{Width: 40, Height: 20})
	for _, line := range strings.Split(h.m.View(), "\n") {
		if w := lipgloss.Width(line); w > 40 {
			t.Fatalf("a %d-column line in a 40-column window: %q", w, plain(line))
		}
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.mode() != modePrompt || h.m.shin != nil {
		t.Fatalf("esc left the field open: mode %s", h.m.mode())
	}
	if !strings.Contains(h.m.status, "nothing sent") {
		t.Fatalf("status = %q", h.m.status)
	}
	if out := result(t, ch); !strings.Contains(out, "got:[]") {
		t.Fatalf("the command read %q, want EOF", out)
	}
	h.keys("x")
	if h.m.input.Value() != "x" {
		t.Fatalf("the composer did not get the keyboard back: %q", h.m.input.Value())
	}
}

// With nothing running there is nothing to type into: the key says so
// and the status does not offer it.
func TestShellInputWithNothingRunning(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Running = &tool.Running{}
	h.m.turn.running, h.m.turn.startedAt = true, time.Now()
	if v := plain(h.m.View()); strings.Contains(v, "types into it") {
		t.Fatalf("the key is offered with nothing running:\n%s", v)
	}
	h.m.turn.running = false
	h.update(altI)
	if h.m.mode() != modePrompt {
		t.Fatalf("mode = %s", h.m.mode())
	}
	if !strings.Contains(h.m.status, "no running command") {
		t.Fatalf("status = %q", h.m.status)
	}
}

// A command that ends while the field is open is not written to: enter
// says so and closes.
func TestShellInputTargetGone(t *testing.T) {
	h := newHarness(t)
	ch := runForeground(t, h, `sleep 0.5`)
	h.update(altI)
	h.keys("late")
	result(t, ch)
	if v := plain(h.m.View()); !strings.Contains(v, "no longer taking input") {
		t.Fatalf("the field does not say its command ended:\n%s", v)
	}
	h.enter()
	if h.m.mode() != modePrompt || !strings.Contains(h.m.status, "nothing sent") {
		t.Fatalf("mode %s, status %q", h.m.mode(), h.m.status)
	}
	if strings.Contains(h.m.status, "late") {
		t.Fatalf("the line is in the status: %q", h.m.status)
	}
}

// With no foreground command, the newest job taking input is the target:
// a prompt the bash tool turned into a job is answered this way.
func TestShellInputAnswersAJob(t *testing.T) {
	h := newHarness(t)
	jobs := &tool.Jobs{Dir: t.TempDir()}
	t.Cleanup(jobs.KillAll)
	h.m.opts.Jobs = jobs
	h.m.opts.Running = &tool.Running{}
	job, err := jobs.Start(t.TempDir(), `read -r x; echo "got:$x"`)
	if err != nil {
		t.Fatal(err)
	}
	h.update(altI)
	if v := plain(h.m.View()); !strings.Contains(v, "job 1 `read -r x") {
		t.Fatalf("the field does not name the job:\n%s", v)
	}
	h.keys("s3cret")
	h.enter()
	if !strings.Contains(h.m.status, "(input sent to job 1") {
		t.Fatalf("status = %q", h.m.status)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := jobs.Wait(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if out, _ := jobs.Output(job.ID, 0); !strings.Contains(out, "got:s3cret") {
		t.Fatalf("job output %q", out)
	}
}

// The user's own !command is a target too: it is the one on screen.
func TestShellInputTypesIntoABangCommand(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Running = &tool.Running{}
	h.keys(`!printf "Password: "; read -r x; echo "bang:$x"`)
	h.enter()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.m.bangRunning.List()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the !command never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Past the watcher's quiet spell: the prompt is printed and the read
	// blocked, which is when a person gets to the key.
	time.Sleep(1500 * time.Millisecond)
	h.update(altI)
	h.keys("yes")
	h.enter()
	if !strings.Contains(h.m.status, "(input sent to `printf") {
		t.Fatalf("status = %q", h.m.status)
	}
	h.pump(func() bool { return !h.m.turn.running })
	if v := plain(h.m.View()); !strings.Contains(v, "bang:yes") {
		t.Fatalf("the !command did not read the line:\n%s", v)
	}
}

// The field is fixed to the command it opened on: a command the model
// starts while a password is being typed does not get it.
func TestShellInputStaysOnItsCommand(t *testing.T) {
	h := newHarness(t)
	run := &tool.Running{}
	h.m.opts.Running = run
	start := func(command string) <-chan string {
		ch := make(chan string, 1)
		go func() {
			raw, _ := json.Marshal(map[string]any{"command": command, "timeout_ms": 20000})
			out, _ := tool.Bash{Root: t.TempDir(), Running: run}.Run(context.Background(), raw)
			ch <- out
		}()
		return ch
	}
	first := start(`sleep 1.5; read -r x; echo "first:[$x]"`)
	for len(run.List()) < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	h.update(altI)
	h.keys("pw")
	second := start(`sleep 1.5; read -r x; echo "second:[$x]"`)
	for len(run.List()) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "first:") {
		t.Fatalf("the field moved to the newer command:\n%s", v)
	}
	h.enter()
	if out := result(t, first); !strings.Contains(out, "first:[pw]") {
		t.Fatalf("first read %q", out)
	}
	if out := result(t, second); !strings.Contains(out, "second:[]") {
		t.Fatalf("the newer command got the line: %q", out)
	}
}
