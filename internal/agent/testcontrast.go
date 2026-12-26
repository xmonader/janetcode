package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/contrast"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/verify"
)

// Test contrast (TestContrast): a turn that changed both code and tests,
// with the tests green, has shown something only if those tests were red
// without the code. internal/contrast runs them in a throwaway copy of the
// tree, once as it is and once with the turn's source changes put back.
// When they pass both times the user is told, and the model once a turn.
//
// It is opt-in until measured: it runs the tests twice more and can send a
// turn back. Every doubt ends in silence. JANETCODE_OFF=testcontrast turns
// it off.

// contrastBudget bounds one check, copy and both runs; past it nothing is
// said. A variable so tests can shorten it.
var contrastBudget = 90 * time.Second

// contrastEvent names the session events the check logs; IsError marks
// one where the tests passed on the old code.
const contrastEvent = "testcontrast"

// contrastState is one turn's part of the check.
type contrastState struct {
	seen int // a.mutations when it last ran
	// found says the turn has a finding on the log, sent that the model
	// has had its note.
	found, sent bool
}

// SetTestContrast turns the check on or off for the turns that follow.
func (a *Agent) SetTestContrast(on bool) {
	a.featMu.Lock()
	a.TestContrast = on
	a.featMu.Unlock()
}

// TestContrastOn is TestContrast, safe to read while a turn runs, and off
// when JANETCODE_OFF names testcontrast.
func (a *Agent) TestContrastOn() bool {
	a.featMu.RLock()
	defer a.featMu.RUnlock()
	return a.TestContrast && !a.Off["testcontrast"]
}

// testContrastGate checks a turn that is about to end. It reports whether
// the turn was sent back with the note.
func (a *Agent) testContrastGate(ctx context.Context, g *contrastState, emit func(Event)) bool {
	// The copy is run with POSIX commands, as the probe ledger's is.
	if !a.TestContrastOn() || runtime.GOOS == "windows" || !a.localTree() || a.mutations == 0 || a.mutations == g.seen || a.readOnly() || a.DryRunOn() {
		return false
	}
	g.seen = a.mutations
	if phase, on := a.acceptPhase(); on && (phase == session.AcceptWriting || phase == session.AcceptProposed) {
		return false
	}
	found := a.testContrast(ctx, emit)
	if ctx.Err() != nil {
		return false
	}
	if found == nil {
		// What was found earlier in the turn is no longer shown.
		if g.found {
			g.found = false
			a.logEvent(session.Event{Type: session.TypeNotice, Turn: a.turnN, Name: contrastEvent, Output: "cleared"})
		}
		return false
	}
	names := found.Tests
	more := ""
	if len(names) > 6 {
		names, more = names[:6], ", …"
	}
	list, _ := secret.Redact(checkLabel(strings.Join(names, ", ") + more))
	summary := "new or changed tests also pass on the code as it was before this turn: " + list
	raw, _ := json.Marshal(map[string]any{"lang": found.Lang, "tests": found.Tests})
	a.logEvent(session.Event{Type: session.TypeNotice, Turn: a.turnN, Name: contrastEvent, IsError: true, Output: summary, Extra: raw})
	g.found = true
	emit(Event{Kind: EvNotice, Text: "test contrast: " + summary})
	if g.sent {
		return false
	}
	g.sent = true
	a.appendHarnessText("[harness] The tests you added or changed also pass on the code as it was before this turn, so they do not show that your change does anything: " + list +
		". If the change is meant to alter behaviour, make a test that fails without it; if it is meant to keep behaviour the same, say so and finish.")
	return true
}

// testContrast returns the plan whose tests passed on the old code, or nil
// when they did not or nothing can be said.
func (a *Agent) testContrast(ctx context.Context, emit func(Event)) *contrast.Plan {
	a.noteSubagentMerges()
	root := a.displayRoot()
	if root == "" || contrast.Preserving(difffuzzTask(root, a.integ.userText)) {
		return nil
	}
	var files []contrast.File
	for _, f := range a.turnFiles(root) {
		if filepath.IsLocal(filepath.FromSlash(f.rel)) {
			files = append(files, contrast.File{Rel: f.rel, Before: f.before, After: f.after, Existed: f.existed, Exists: f.exists})
		}
	}
	gate, untrusted := a.VerifyGate()
	if len(files) == 0 || untrusted {
		return nil
	}
	commands, timeout := a.contrastCommands(root, gate)
	plan, ok := contrast.Select(files, commands, func(rel string) []byte {
		data, _ := readSmall(filepath.Join(root, filepath.FromSlash(rel)))
		return data
	})
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, contrastBudget)
	defer cancel()
	tmp, err := os.MkdirTemp("", "janetcode-contrast-*")
	if err != nil {
		return nil
	}
	defer removeCopy(tmp)
	dir := filepath.Join(tmp, filepath.Base(root))
	if copyTree(root, dir, ledgerCopyBudget) != nil || unshareCaches(dir) != nil || ctx.Err() != nil {
		return nil
	}
	emit(Event{Kind: EvNotice, Text: "test contrast: running the changed tests against the code before this turn"})
	run := func(c context.Context, command string) (bool, string) {
		r := &verify.Runner{Config: verify.Config{Commands: []string{command}, Timeout: timeout}, Cwd: dir}
		res := r.Run(c)
		if len(res.Runs) == 0 {
			return false, ""
		}
		return res.Failed == "", res.Runs[0].Output
	}
	if !contrast.Check(ctx, plan, root, dir, run, func() error { return restoreInCopy(dir, plan.Source) }) {
		return nil
	}
	return &plan
}

// contrastCommands are the commands the check may narrow, and their
// timeout in seconds: the trusted verify gate's, then the test runs the
// turn itself saw pass, newest first. Those the model ran are left out
// when a permission rule denies them, and under /sandbox, which verify
// commands run outside of and the model's own runs did not.
func (a *Agent) contrastCommands(root string, gate *verify.Runner) ([]string, int) {
	var out []string
	timeout := 0
	if gate.Enabled() {
		out, timeout = append(out, gate.Config.Commands...), gate.Config.Timeout
	}
	if a.Log == nil || a.Sandbox.Enabled() {
		return out, timeout
	}
	events := a.logEvents()
	for _, e := range slices.Backward(events) {
		if e.Turn != a.turnN || e.Type != session.TypeToolResult || e.Name != "bash" || refused(e) || runFailed(e) || neverRan(e) {
			continue
		}
		cmd := shell.TrimWorkspaceCd(shell.CommandOf(e.Arguments), root)
		run, ok := shell.TestRunOf(cmd)
		if !ok {
			continue
		}
		input, _ := json.Marshal(map[string]string{"command": run})
		u := llm.Block{Type: llm.BlockToolUse, Name: "bash", Input: input}
		if _, verdict, _, hard := a.ruleDecision(&u); hard == "" && verdict != perm.Denied {
			out = append(out, run)
		}
	}
	return out, timeout
}

// removeCopy deletes the throwaway copy, a directory a test made read-only
// included. Links are removed, never followed.
func removeCopy(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// unshareCaches makes each linked node_modules of a throwaway copy a
// directory of links to its packages, so that a runner's caches
// (.cache, .vite) are written in the copy and not in the work tree.
func unshareCaches(dir string) error {
	var linked []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "node_modules" {
			if d.Type()&os.ModeSymlink != 0 {
				linked = append(linked, p)
			} else if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return err
	})
	for _, p := range linked {
		to, lerr := os.Readlink(p)
		if lerr != nil {
			return lerr
		}
		entries, lerr := os.ReadDir(to)
		if lerr != nil {
			return lerr
		}
		if lerr := errors.Join(os.Remove(p), os.Mkdir(p, 0o755)); lerr != nil {
			return lerr
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") && e.Name() != ".bin" {
				continue
			}
			if lerr := os.Symlink(filepath.Join(to, e.Name()), filepath.Join(p, e.Name())); lerr != nil {
				return lerr
			}
		}
	}
	return err
}

// restoreInCopy writes files as they were before the turn into the copy at dir.
// Nothing outside the copy is written, whatever the tree links to.
func restoreInCopy(dir string, files []contrast.File) error {
	top, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		p := filepath.Join(top, filepath.FromSlash(f.Rel))
		// The nearest directory there is must lie inside the copy.
		at := filepath.Dir(p)
		for {
			if _, err := os.Lstat(at); err == nil {
				break
			}
			at = filepath.Dir(at)
		}
		real, err := filepath.EvalSymlinks(at)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(top, real); err != nil || !filepath.IsLocal(rel) {
			return errors.New("a changed file is reached through a link out of the tree")
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !f.Existed {
			continue
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, f.Before, 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// foldContrast is what the turn's last check found, or "".
func foldContrast(events []session.Event, turn int) string {
	found := ""
	for _, e := range events {
		if e.Type == session.TypeNotice && e.Name == contrastEvent && e.Turn == turn {
			found = ""
			if e.IsError {
				found = e.Output
			}
		}
	}
	return found
}
