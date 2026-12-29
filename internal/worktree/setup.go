package worktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/gitx"
	"github.com/xmonader/janetcode/internal/procgroup"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/trust"
)

// ProjectFile is the project-supplied worktree setup file, relative to
// the main checkout. It is read from the main checkout, never from a new
// branch or a worktree being removed.
const ProjectFile = ".janetcode/worktree.json"

// DefaultTimeoutSeconds bounds one setup or teardown command when the
// file does not name timeout_seconds.
const DefaultTimeoutSeconds = 600

// SetupConfig is .janetcode/worktree.json's shape. timeout_seconds is the
// per-command limit, as in verify.json.
type SetupConfig struct {
	Copy           []string `json:"copy,omitempty"`
	Setup          []string `json:"setup,omitempty"`
	Teardown       []string `json:"teardown,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

func (c SetupConfig) timeout() time.Duration {
	if c.TimeoutSeconds > 0 {
		return time.Duration(c.TimeoutSeconds) * time.Second
	}
	return DefaultTimeoutSeconds * time.Second
}

// describe says on one line what the file does, for whoever is about to
// trust it. Its text is the repository's, so it is shown without escapes.
func (c SetupConfig) describe() string {
	var parts []string
	for _, l := range []struct {
		verb  string
		items []string
	}{{"copy", c.Copy}, {"run at setup", c.Setup}, {"run at teardown", c.Teardown}} {
		if len(l.items) == 0 {
			continue
		}
		quoted := make([]string, len(l.items))
		for i, it := range l.items {
			shown, _ := secret.Redact(it)
			quoted[i] = "`" + textfmt.OneLine(textfmt.StripUnsafeANSI(shown)) + "`"
		}
		parts = append(parts, l.verb+" "+strings.Join(quoted, ", "))
	}
	if len(parts) == 0 {
		return "do nothing"
	}
	return strings.Join(parts, "; ")
}

// LoadProject reads and validates mainRoot's ProjectFile. A missing file
// gives an empty config and "" hash. The hash identifies the exact
// content the user approved, as in internal/verify.
func LoadProject(mainRoot string) (SetupConfig, string, error) {
	p := filepath.Join(mainRoot, filepath.FromSlash(ProjectFile))
	fi, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return SetupConfig{}, "", nil
	}
	if err != nil {
		return SetupConfig{}, "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return SetupConfig{}, "", fmt.Errorf("%s: not a regular file or over 1 MiB", ProjectFile)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return SetupConfig{}, "", err
	}
	var c SetupConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return SetupConfig{}, "", fmt.Errorf("%s: %w", ProjectFile, err)
	}
	if c.TimeoutSeconds < 0 {
		return SetupConfig{}, "", fmt.Errorf("%s: timeout_seconds cannot be negative", ProjectFile)
	}
	for i, pat := range c.Copy {
		if err := validateCopyPattern(pat); err != nil {
			return SetupConfig{}, "", fmt.Errorf("%s: copy[%d]: %w", ProjectFile, i, err)
		}
	}
	for field, list := range map[string][]string{"setup": c.Setup, "teardown": c.Teardown} {
		for i, cmd := range list {
			if strings.TrimSpace(cmd) == "" {
				return SetupConfig{}, "", fmt.Errorf("%s: %s command %d is empty", ProjectFile, field, i+1)
			}
		}
	}
	sum := sha256.Sum256(data)
	return c, hex.EncodeToString(sum[:]), nil
}

// validateCopyPattern refuses absolute paths, .. segments, .git and
// backslashes (which would be separators on Windows and literal elsewhere).
func validateCopyPattern(p string) error {
	if strings.TrimSpace(p) == "" {
		return errors.New("pattern is empty")
	}
	if strings.Contains(p, `\`) {
		return fmt.Errorf("%q: use / as the separator", p)
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || filepath.VolumeName(p) != "" {
		return fmt.Errorf("%q: absolute paths are not allowed", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("%q: .. segments are not allowed", p)
		}
		if strings.EqualFold(seg, ".git") {
			return fmt.Errorf("%q: .git paths are not allowed", p)
		}
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return fmt.Errorf("%q: must name files inside the checkout", p)
	}
	return nil
}

// CommandOpts wires a /worktree call to the project's trust store and
// gate, with a progress callback for long copy and command runs. A zero
// value trusts nothing and runs nothing from worktree.json.
type CommandOpts struct {
	Store    trust.Store
	Gate     *trust.Gate
	Progress func(string)
}

func (o CommandOpts) trusted(mainRoot, hash string) bool {
	return o.Gate.Exec(mainRoot, o.Store.Trusted(trust.WorktreeKey(mainRoot), hash))
}

func progressf(o CommandOpts, line string) {
	if o.Progress != nil {
		o.Progress(line)
	}
}

// MainCheckout returns the repository's main working tree (first entry
// in git's worktree list, even when called from a linked worktree) and
// its shared .git directory. Paths are cleaned and symlinks resolved so
// trust keys match however the caller reached the checkout.
func MainCheckout(ctx context.Context, repo string) (mainRoot, common string, err error) {
	common, err = commonDir(ctx, repo)
	if err != nil {
		return "", "", fmt.Errorf("worktree: %s is not a git repository", repo)
	}
	out, err := gitx.Run(ctx, repo, nil, "worktree", "list", "--porcelain")
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			if p, ok := strings.CutPrefix(strings.TrimSpace(line), "worktree "); ok && p != "" {
				return resolve(p), common, nil
			}
		}
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), common, nil
	}
	return "", "", fmt.Errorf("worktree: cannot find the main checkout of %s", repo)
}

// NewManaged opens the managed worktree for branch and, only when it was
// newly created, applies mainRoot's trusted worktree.json copy and setup
// steps. The returned note describes what ran or why it was skipped.
// A failure leaves the worktree on disk and returns its path and the
// failed command with the last lines of output in the error.
func NewManaged(ctx context.Context, repo, branch string, opts CommandOpts) (wt *Tree, note string, err error) {
	mainRoot, common, err := MainCheckout(ctx, repo)
	if err != nil {
		return nil, "", err
	}
	cfg, hash, err := LoadProject(mainRoot)
	if err != nil {
		return nil, "", err
	}
	wt, err = Open(ctx, mainRoot, branch)
	if err != nil {
		return nil, "", err
	}
	hasSetup := len(cfg.Copy) > 0 || len(cfg.Setup) > 0
	if !wt.Created {
		if hasSetup {
			return wt, " · setup not run again on a reused worktree", nil
		}
		return wt, "", nil
	}
	if !hasSetup {
		return wt, "", nil
	}
	if !opts.trusted(mainRoot, hash) {
		return wt, " · skipped " + ProjectFile + " (not trusted, so nothing was copied or run; it would " + cfg.describe() + "; trust with /trust full or /worktree trust)", nil
	}
	var copied []string
	if len(cfg.Copy) > 0 {
		progressf(opts, "worktree: copying files from "+ProjectFile)
		copied, err = copyFiles(mainRoot, wt.Path, cfg.Copy)
		if err != nil {
			return wt, "", fmt.Errorf("worktree: copy failed in %s (worktree left in place):\n%w", wt.Path, err)
		}
	}
	excludeNote := excludeCopied(common, copied)
	var ran int
	if len(cfg.Setup) > 0 {
		if fail := runFileCommands(ctx, wt.Path, "setup", cfg.Setup, cfg.timeout(), opts.Progress); fail != nil {
			return wt, "", fmt.Errorf("worktree: setup failed in %s (worktree left in place):\n%s", wt.Path, fail.detail())
		}
		ran = len(cfg.Setup)
	}
	parts := []string{}
	if len(copied) > 0 {
		parts = append(parts, "copied "+textfmt.Plural(len(copied), "file"))
	}
	if ran > 0 {
		parts = append(parts, "ran "+textfmt.Plural(ran, "setup command"))
	}
	summary := " · setup done"
	if len(parts) > 0 {
		summary = " · setup: " + strings.Join(parts, ", ")
	}
	return wt, summary + excludeNote, nil
}

// copyFiles copies matching regular files from mainRoot to wtPath. It
// never overwrites an existing destination, keeps file modes, refuses
// symlinks that resolve outside mainRoot, and skips directories.
func copyFiles(mainRoot, wtPath string, patterns []string) ([]string, error) {
	realMain := resolve(mainRoot)
	realWt := resolve(wtPath)
	var copied []string
	for _, pat := range patterns {
		if err := validateCopyPattern(pat); err != nil {
			return nil, err
		}
		matches, err := filepath.Glob(filepath.Join(realMain, filepath.FromSlash(path.Clean(pat))))
		if err != nil {
			return nil, fmt.Errorf("copy %q: bad pattern: %w", pat, err)
		}
		sort.Strings(matches)
		for _, src := range matches {
			rel, err := filepath.Rel(realMain, src)
			if err != nil || !within(src, realMain) {
				return nil, fmt.Errorf("copy %q: %s is outside the main checkout", pat, src)
			}
			info, err := os.Stat(src)
			if errors.Is(err, fs.ErrNotExist) {
				continue // dangling symlink or raced away
			}
			if err != nil {
				return nil, fmt.Errorf("copy %q: %w", pat, err)
			}
			if info.IsDir() {
				continue
			}
			realSrc := resolve(src)
			if !within(realSrc, realMain) {
				return nil, fmt.Errorf("copy %q: %s follows a symlink outside the main checkout", pat, rel)
			}
			realRel, rerr := filepath.Rel(realMain, realSrc)
			if rerr != nil || hasGitSegment(rel) || hasGitSegment(realRel) {
				return nil, fmt.Errorf("copy %q: %s touches .git", pat, rel)
			}
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("copy %q: %s is not a regular file", pat, rel)
			}
			dst := filepath.Join(realWt, rel)
			if err := mkdirInside(realWt, filepath.Dir(dst)); err != nil {
				return nil, fmt.Errorf("copy %q: %w", pat, err)
			}
			in, err := os.Open(realSrc)
			if err != nil {
				return nil, fmt.Errorf("copy %q: %w", pat, err)
			}
			out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
			if errors.Is(err, fs.ErrExist) {
				_ = in.Close()
				continue // never overwrite what checkout (or an earlier entry) made
			}
			if err != nil {
				_ = in.Close()
				return nil, fmt.Errorf("copy %q: %w", pat, err)
			}
			_, copyErr := io.Copy(out, in)
			if copyErr == nil {
				copyErr = out.Chmod(info.Mode().Perm()) // keep modes past umask
			}
			if closeErr := out.Close(); copyErr == nil {
				copyErr = closeErr
			}
			_ = in.Close()
			if copyErr != nil {
				_ = os.Remove(dst)
				return nil, fmt.Errorf("copy %q: %w", pat, copyErr)
			}
			copied = append(copied, filepath.ToSlash(rel))
		}
	}
	return copied, nil
}

func hasGitSegment(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

// mkdirInside makes dir, checking before and after that neither it nor
// an existing ancestor resolves outside rootDir.
func mkdirInside(rootDir, dir string) error {
	existing := dir
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		up := filepath.Dir(existing)
		if up == existing || !within(up, rootDir) {
			return fmt.Errorf("cannot create directory %s", dir)
		}
		existing = up
	}
	if !within(resolve(existing), rootDir) {
		return fmt.Errorf("directory %s is a symlink outside the worktree", existing)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if !within(resolve(dir), rootDir) {
		return fmt.Errorf("directory %s resolves outside the worktree", dir)
	}
	return nil
}

// excludeCopied lists copied paths in the repository's local
// info/exclude so they never show as untracked dirt, make /worktree
// remove call the worktree dirty, or get swept into git add .
// info/exclude is local and never committed; it is read by every worktree.
func excludeCopied(commonDirPath string, rels []string) string {
	if len(rels) == 0 {
		return ""
	}
	p := filepath.Join(commonDirPath, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return " · warning: could not add copied files to git exclude: " + err.Error()
	}
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return " · warning: could not read git info/exclude: " + err.Error()
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var b strings.Builder
	if len(data) > 0 && data[len(data)-1] != '\n' {
		b.WriteByte('\n')
	}
	added := 0
	for _, rel := range rels {
		line := "/" + rel
		if have[line] {
			continue
		}
		have[line] = true
		b.WriteString(line + "\n")
		added++
	}
	if added == 0 {
		return ""
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return " · warning: could not write git info/exclude: " + err.Error()
	}
	_, werr := io.WriteString(f, b.String())
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr != nil {
		return " · warning: could not write git info/exclude: " + werr.Error()
	}
	return ""
}

// CmdFailure is one failed setup or teardown command, already redacted.
type CmdFailure struct {
	Command   string
	Exit      int
	Tail      string
	TimedOut  bool
	Cancelled bool
}

func (f *CmdFailure) detail() string {
	tail := f.Tail
	if strings.TrimSpace(tail) == "" {
		tail = "(no output)"
	}
	extra := ""
	if f.TimedOut {
		extra = " (timed out)"
	}
	return fmt.Sprintf("command: %s\nexit code: %d%s\nlast output:\n%s", f.Command, f.Exit, extra, tail)
}

// runFileCommands runs commands in dir in order and stops at the first
// failure. Each command gets its own timeout and dies with its process
// group on cancellation (the same helper verify commands use).
func runFileCommands(ctx context.Context, dir, label string, cmds []string, timeout time.Duration, progress func(string)) *CmdFailure {
	for _, raw := range cmds {
		shown, _ := secret.Redact(raw)
		shown = textfmt.TruncateTo(textfmt.StripUnsafeANSI(shown), 300)
		if progress != nil {
			progress(fmt.Sprintf("worktree: %s running %s", label, shown))
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		cmd := shell.Command(cctx, raw)
		shell.Supervise(cmd)
		cmd.Dir = dir
		cmd.Env = append(shell.ScrubEnv(os.Environ()), "JANETCODE_WORKTREE=1")
		out := &tailWriter{max: 16 << 10}
		cmd.Stdout, cmd.Stderr = out, out
		err := procgroup.Run(cmd)
		timedOut := errors.Is(cctx.Err(), context.DeadlineExceeded)
		cancelled := ctx.Err() != nil
		cancel()
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
		if err == nil {
			continue
		}
		red, _ := secret.Redact(out.String())
		red = textfmt.StripUnsafeANSI(red)
		exit := 1
		var ee *exec.ExitError
		switch {
		case timedOut:
			exit = 124
		case errors.As(err, &ee):
			exit = ee.ExitCode()
		}
		lines := strings.Split(strings.TrimRight(red, "\n"), "\n")
		const maxLines = 12
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		tail := textfmt.TailBytes(strings.TrimSpace(strings.Join(lines, "\n")), 3000)
		return &CmdFailure{Command: shown, Exit: exit, Tail: tail, TimedOut: timedOut, Cancelled: cancelled}
	}
	return nil
}

// tailWriter keeps the last max bytes written; os/exec hands stdout and
// stderr one pipe when both are the same writer, so writes are serial.
type tailWriter struct {
	max  int
	data []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.data = append(w.data, p...)
	if over := len(w.data) - w.max; over > 0 {
		w.data = append([]byte(nil), w.data[over:]...)
	}
	return n, nil
}

func (w *tailWriter) String() string { return string(w.data) }
