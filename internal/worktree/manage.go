package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/gitx"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/trust"
)

// Info is one managed worktree: a checkout janetcode made under the
// repository's git directory (Open).
type Info struct {
	Branch  string
	Path    string
	Dirty   bool
	Commits int // commits on the branch that the repository's own HEAD lacks
	Missing bool
	// Head is the commit checked out. With no Branch (a detached HEAD, a
	// rebase in progress) it may be all that holds the work.
	Head string
}

// root is the directory managed worktrees live in.
func root(ctx context.Context, repo string) (string, error) {
	common, err := commonDir(ctx, repo)
	if err != nil {
		return "", fmt.Errorf("worktree: %s is not a git repository", repo)
	}
	return filepath.Join(common, "janetcode-worktrees"), nil
}

// List returns the managed worktrees of the repository, sorted by branch.
func List(ctx context.Context, repo string) ([]Info, error) {
	dir, err := root(ctx, repo)
	if err != nil {
		return nil, err
	}
	out, err := gitx.Run(ctx, repo, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	base := resolve(dir)
	var infos []Info
	var cur *Info
	flush := func() {
		if cur != nil {
			infos = append(infos, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			p := strings.TrimPrefix(line, "worktree ")
			if strings.HasPrefix(resolve(p), base+string(filepath.Separator)) {
				cur = &Info{Path: p}
			}
		case cur != nil && strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case cur != nil && strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case cur != nil && line == "prunable" || cur != nil && strings.HasPrefix(line, "prunable "):
			cur.Missing = true
		}
	}
	flush()
	head, _ := gitx.Run(ctx, repo, nil, "rev-parse", "--abbrev-ref", "HEAD")
	for i := range infos {
		in := &infos[i]
		if _, err := os.Stat(in.Path); err != nil {
			in.Missing = true
			continue
		}
		if st, err := gitx.Run(ctx, in.Path, nil, "status", "--porcelain"); err == nil {
			in.Dirty = strings.TrimSpace(st) != ""
		}
		if head != "" && head != "HEAD" && in.Branch != "" {
			if n, err := gitx.Run(ctx, repo, nil, "rev-list", "--count", head+".."+in.Branch); err == nil {
				fmt.Sscanf(n, "%d", &in.Commits)
			}
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Branch < infos[j].Branch })
	return infos, nil
}

// unbranched counts the commits of a detached worktree that no branch or
// tag holds: removing it leaves nothing pointing at them. janetcode's own
// snapshot refs do not count, since they are dropped with their turn.
func unbranched(ctx context.Context, repo string, in Info) (int, error) {
	if in.Branch != "" || in.Head == "" || strings.Trim(in.Head, "0") == "" {
		return 0, nil
	}
	out, err := gitx.Run(ctx, repo, nil, "rev-list", "--count", in.Head, "--not", "--branches", "--tags", "--remotes")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// Remove deletes the managed worktree for name (a branch or its directory
// name). A checkout with uncommitted changes, or with commits on no
// branch, is refused unless force is set; the branch itself is always
// kept, so committed work is not lost by accident.
// keepPath, when set, is the session's own working directory, which is
// never removed from under it. Callers that want worktree.json teardown
// first use Command's remove subcommand.
func Remove(ctx context.Context, repo, name, keepPath string, force bool) (Info, error) {
	in, _, err := removeTree(ctx, repo, name, keepPath, force, nil)
	return in, err
}

// beforeRemove, when set, runs after the safety checks and before git
// worktree remove; its note is appended to the result and its error
// stops removal. Keeping safety checks first means a dirty refusal does
// not run teardown commands needlessly.
func removeTree(ctx context.Context, repo, name, keepPath string, force bool, beforeRemove func(Info) (string, error)) (Info, string, error) {
	infos, err := List(ctx, repo)
	if err != nil {
		return Info{}, "", err
	}
	name = strings.TrimSpace(name)
	var hit *Info
	for i := range infos {
		if infos[i].Branch == name || filepath.Base(infos[i].Path) == sanitize(name) {
			hit = &infos[i]
			break
		}
	}
	if hit == nil {
		return Info{}, "", fmt.Errorf("worktree: no managed worktree %q · /worktree list shows them", name)
	}
	if keepPath != "" && within(resolve(keepPath), resolve(hit.Path)) {
		return *hit, "", fmt.Errorf("worktree: %s is where this session is working; leave it first", hit.Branch)
	}
	if hit.Dirty && !force {
		return *hit, "", fmt.Errorf("worktree: %s has uncommitted changes that removing would lose · rerun with --force to discard them", hit.Branch)
	}
	if !force {
		n, err := unbranched(ctx, repo, *hit)
		if err != nil {
			return *hit, "", gitx.Wrapf(err, "worktree: cannot tell whether %s has commits that are on no branch", hit.Path)
		}
		if n > 0 {
			return *hit, "", fmt.Errorf("worktree: %s has %s on no branch (HEAD is detached at %s) that removing would lose · keep them with git branch <name> %s, or rerun with --force to discard them", hit.Path, textfmt.Plural(n, "commit"), gitx.Short(hit.Head), gitx.Short(hit.Head))
		}
	}
	extra := ""
	if beforeRemove != nil {
		note, err := beforeRemove(*hit)
		if err != nil {
			return *hit, "", err
		}
		extra = note
	}
	args := []string{"worktree", "remove"}
	if force || hit.Missing {
		args = append(args, "--force")
	}
	args = append(args, hit.Path)
	if _, err := gitx.Run(ctx, repo, nil, args...); err != nil {
		return *hit, "", gitx.Wrapf(err, "worktree: git %s", strings.Join(args, " "))
	}
	_, _ = gitx.Run(ctx, repo, nil, "worktree", "prune")
	return *hit, extra, nil
}

// Result is what /worktree decided: text to show, and a directory the
// session should move into (empty when it stays put).
type Result struct {
	Text  string
	Enter string
	Err   error
}

// Command runs /worktree arg for a session working in cwd without a
// trust gate: list and worktrees without a worktree.json behave as before,
// and any worktree.json is left untouched (untrusted). Front-ends pass
// their store and gate through CommandWith.
func Command(ctx context.Context, cwd, arg string) Result {
	return CommandWith(ctx, cwd, arg, CommandOpts{})
}

// CommandWith runs /worktree arg: new <name>, list, remove <name> [--force],
// trust. It does file copies and shell commands, so front-ends call it off
// their UI goroutine and cancel through ctx.
func CommandWith(ctx context.Context, cwd, arg string, opts CommandOpts) Result {
	f := strings.Fields(arg)
	if len(f) == 0 {
		f = []string{"list"}
	}
	switch f[0] {
	case "new", "create", "add":
		if len(f) < 2 {
			return Result{Err: fmt.Errorf("usage: /worktree new <name>")}
		}
		wt, note, err := NewManaged(ctx, cwd, f[1], opts)
		if err != nil {
			return Result{Err: err}
		}
		verb := "reusing"
		if wt.Created {
			verb = "created"
		}
		return Result{Text: fmt.Sprintf("worktree: %s %s on branch %s%s · session moved there", verb, wt.Path, wt.Branch, note), Enter: wt.Path}
	case "list", "ls":
		infos, err := List(ctx, cwd)
		if err != nil {
			return Result{Err: err}
		}
		return Result{Text: Format(infos, cwd)}
	case "trust":
		mainRoot, _, err := MainCheckout(ctx, cwd)
		if err != nil {
			return Result{Err: err}
		}
		_, hash, err := LoadProject(mainRoot)
		if err != nil {
			return Result{Err: err}
		}
		if hash == "" {
			return Result{Err: fmt.Errorf("no %s in %s to trust", ProjectFile, mainRoot)}
		}
		if opts.Gate != nil {
			if st := opts.Gate.State(mainRoot); st.Decided && st.Level != trust.Full {
				return Result{Err: fmt.Errorf("project trust is %s: /trust full enables the files this project runs", st.Level)}
			}
		}
		key := trust.WorktreeKey(mainRoot)
		if opts.Gate.Exec(mainRoot, opts.Store.Trusted(key, hash)) {
			return Result{Text: "worktree: " + ProjectFile + " is already trusted"}
		}
		if err := opts.Store.Trust(key, hash); err != nil {
			return Result{Err: fmt.Errorf("record trust: %w", err)}
		}
		opts.Gate.Invalidate()
		return Result{Text: "worktree: trusted " + ProjectFile + " · new worktrees now copy its files and run its setup"}
	case "remove", "rm", "delete":
		force := false
		var name string
		for _, a := range f[1:] {
			if a == "--force" || a == "-f" {
				force = true
			} else {
				name = a
			}
		}
		if name == "" {
			return Result{Err: fmt.Errorf("usage: /worktree remove <name> [--force]")}
		}
		in, extra, err := removeTree(ctx, cwd, name, cwd, force, teardownBefore(ctx, cwd, opts, force))
		if err != nil {
			return Result{Err: err}
		}
		if in.Branch == "" {
			return Result{Text: "worktree: removed " + in.Path + extra}
		}
		return Result{Text: fmt.Sprintf("worktree: removed %s · branch %s is kept (git branch -d %s when merged)%s", in.Path, in.Branch, in.Branch, extra)}
	}
	return Result{Err: fmt.Errorf("usage: /worktree new <name> | list | remove <name> [--force] | trust")}
}

// teardownBefore returns the hook removeTree runs just before git removes
// the checkout. Teardown commands are read from the main checkout's file,
// run in the worktree being removed, and gated on its trust just like
// setup. An untrusted file runs nothing: teardown is skipped with a note
// and removal goes ahead.
func teardownBefore(ctx context.Context, cwd string, opts CommandOpts, force bool) func(Info) (string, error) {
	return func(hit Info) (string, error) {
		mainRoot, _, err := MainCheckout(ctx, cwd)
		if err != nil {
			return "", err
		}
		cfg, hash, err := LoadProject(mainRoot)
		if err != nil {
			return teardownFailureNote(force, "worktree: "+ProjectFile+" could not be read ("+err.Error()+")")
		}
		if len(cfg.Teardown) == 0 {
			return "", nil
		}
		if !opts.trusted(mainRoot, hash) {
			return " · teardown skipped: " + ProjectFile + " is not trusted (/trust full or /worktree trust)", nil
		}
		if fail := runFileCommands(ctx, hit.Path, "teardown", cfg.Teardown, cfg.timeout(), opts.Progress); fail != nil {
			return teardownFailureNote(force, "worktree teardown failed:\n"+fail.detail())
		}
		return " · teardown ran " + textfmt.Plural(len(cfg.Teardown), "command"), nil
	}
}

func teardownFailureNote(force bool, detail string) (string, error) {
	if !force {
		return "", errors.New(detail + "\nremoval stopped; rerun with --force to remove anyway")
	}
	return " · teardown failed (removed anyway with --force):\n" + detail, nil
}

// Format lists worktrees one per line, marking the one cwd is in.
func Format(infos []Info, cwd string) string {
	if len(infos) == 0 {
		return "no managed worktrees · /worktree new <name> makes one"
	}
	var sb strings.Builder
	for _, in := range infos {
		mark := " "
		if resolve(cwd) == resolve(in.Path) {
			mark = "*"
		}
		var notes []string
		if in.Missing {
			notes = append(notes, "directory missing")
		}
		if in.Dirty {
			notes = append(notes, "uncommitted changes")
		}
		if in.Commits > 0 {
			notes = append(notes, fmt.Sprintf("%d commit(s) ahead", in.Commits))
		}
		if len(notes) == 0 {
			notes = append(notes, "clean")
		}
		name := in.Branch
		if name == "" {
			name = "(detached at " + gitx.Short(in.Head) + ")"
		}
		fmt.Fprintf(&sb, "%s %-24s %s · %s\n", mark, name, strings.Join(notes, ", "), in.Path)
	}
	return strings.TrimRight(sb.String(), "\n")
}

// within reports whether path is dir or somewhere under it, so a session
// working in a subdirectory of a worktree keeps it too.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
