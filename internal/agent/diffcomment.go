package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/cmdresult"
	"github.com/xmonader/janetcode/internal/gitx"
)

// This file is the comments on the diff: /diff comment, comments, drop
// and send, shared by the terminal and the web UI, and the same shape as
// the comments on a plan (plancmd.go). A comment keeps the diff lines it
// was written on, so that what is sent is what was read, whatever the
// tree holds by then.

// DiffRevisePrompt rides with the comments when the session is idle.
const DiffRevisePrompt = "Address every review comment above."

// DiffComment is one remark on lines of the working tree's diff against
// HEAD, numbered as the new side of the diff numbers them.
type DiffComment struct {
	Path     string
	From, To int // 0 when the comment is on a deleted file as a whole
	Text     string
	Quote    string // the diff lines it was written on
}

// Ref is the file and lines, as /diff comment takes them.
func (c DiffComment) Ref() string {
	switch {
	case c.From == 0:
		return c.Path
	case c.To == c.From:
		return fmt.Sprintf("%s:%d", c.Path, c.From)
	}
	return fmt.Sprintf("%s:%d-%d", c.Path, c.From, c.To)
}

// DiffComments is what has been written and not yet sent.
func (a *Agent) DiffComments() []DiffComment { return slices.Clone(a.diffComments) }

// DiffCommentVerb reports whether the words after /diff are about
// comments rather than a path to show.
func DiffCommentVerb(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "comment", "drop":
		return len(args) > 1
	case "comments", "send":
		return len(args) == 1
	}
	return false
}

// DiffCommand runs /diff comment, comments, drop and send. arg is the
// line after /diff. A Result's Handover is the turn to start; running
// says a turn is already in flight.
func (a *Agent) DiffCommand(ctx context.Context, arg string, running bool) (cmdresult.Result, error) {
	verb, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	switch verb {
	case "comment":
		return a.diffComment(ctx, rest)
	case "comments":
		return a.diffList(ctx), nil
	case "drop":
		return a.diffDrop(rest), nil
	case "send":
		return a.diffSend(ctx, running), nil
	}
	return cmdresult.Result{Error: "usage: /diff comment <file:line[-line]> <text> | comments | drop <n|all> | send"}, nil
}

func (a *Agent) diffComment(ctx context.Context, arg string) (cmdresult.Result, error) {
	ref, text, _ := strings.Cut(arg, " ")
	text = strings.TrimSpace(text)
	c := DiffComment{Path: ref, Text: text}
	if path, span, ok := cutLast(ref, ":"); ok {
		from, to, isRange := strings.Cut(span, "-")
		if !isRange {
			to = from
		}
		n, err1 := strconv.Atoi(from)
		m, err2 := strconv.Atoi(to)
		if err1 != nil || err2 != nil || n < 1 || m < n {
			return cmdresult.Result{Error: "usage: /diff comment <file:line> or <file:from-to> <text>"}, nil
		}
		c.Path, c.From, c.To = path, n, m
	}
	if text == "" {
		return cmdresult.Result{Error: "a comment needs something to say: /diff comment " + ref + " <what you want changed>"}, nil
	}
	c, err := a.QuoteDiffComment(ctx, c)
	if err != nil {
		return cmdresult.Result{Error: err.Error()}, nil
	}
	return cmdresult.Result{Notes: []string{a.AddDiffComment(c)}}, nil
}

// QuoteDiffComment fills in the diff lines c is written on, or says why
// those lines cannot be named. It only reads the repository, so /diff view
// runs it off the UI goroutine; AddDiffComment keeps the result.
func (a *Agent) QuoteDiffComment(ctx context.Context, c DiffComment) (DiffComment, error) {
	quote, err := a.diffQuote(ctx, c.Path, c.From, c.To)
	c.Quote = quote
	return c, err
}

// AddDiffComment keeps a quoted comment until it is sent, and says so.
func (a *Agent) AddDiffComment(c DiffComment) string {
	a.diffComments = append(a.diffComments, c)
	return fmt.Sprintf("%s commented · %d waiting · /diff send sends them", c.Ref(), len(a.diffComments))
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i <= 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// DiffCommentStale reports that the diff no longer reads as c quotes it.
// It only reads the repository.
func (a *Agent) DiffCommentStale(ctx context.Context, c DiffComment) bool { return a.stale(ctx, c) }

// stale reports that the lines a comment quotes are no longer what the
// diff shows there.
func (a *Agent) stale(ctx context.Context, c DiffComment) bool {
	now, err := a.diffQuote(ctx, c.Path, c.From, c.To)
	return err != nil || now != c.Quote
}

func (a *Agent) diffList(ctx context.Context) cmdresult.Result {
	if len(a.diffComments) == 0 {
		return cmdresult.Result{Notes: []string{"no comments on the diff: /diff comment <file:line> <text>"}}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %d comment(s) on the diff\n", len(a.diffComments))
	for i, c := range a.diffComments {
		old := ""
		if a.stale(ctx, c) {
			old = "  (the diff changed since)"
		}
		fmt.Fprintf(&sb, "%d. %s%s\n   %s\n", i+1, c.Ref(), old, c.Text)
	}
	return cmdresult.Result{SheetTitle: "comments", Sheet: sb.String(),
		Tips: []string{"/diff send sends them all at once · /diff drop <n|all> removes one"}}
}

func (a *Agent) diffDrop(arg string) cmdresult.Result {
	if arg == "all" {
		n := len(a.diffComments)
		a.diffComments = nil
		return cmdresult.Result{Notes: []string{fmt.Sprintf("%d comment(s) dropped", n)}}
	}
	i, err := strconv.Atoi(arg)
	if err != nil || i < 1 || i > len(a.diffComments) {
		return cmdresult.Result{Error: fmt.Sprintf("usage: /diff drop <n|all>, n as /diff comments numbers them (%d waiting)", len(a.diffComments))}
	}
	ref := a.diffComments[i-1].Ref()
	a.diffComments = slices.Delete(a.diffComments, i-1, i)
	return cmdresult.Result{Notes: []string{fmt.Sprintf("dropped the comment on %s · %d waiting", ref, len(a.diffComments))}}
}

func (a *Agent) diffSend(ctx context.Context, running bool) cmdresult.Result {
	if len(a.diffComments) == 0 {
		return cmdresult.Result{Error: "no comments collected: /diff <path>, then /diff comment <file:line> <text>"}
	}
	var sb strings.Builder
	sb.WriteString("Review comments on the current diff against HEAD. Line numbers are the new side's.\n")
	stale := 0
	for i, c := range a.diffComments {
		fmt.Fprintf(&sb, "\n%d. %s\n", i+1, c.Ref())
		if a.stale(ctx, c) {
			stale++
			sb.WriteString("The diff changed after this comment was written. The lines quoted are the ones it was written on; find them again rather than trusting the line numbers.\n")
		}
		if c.Quote != "" {
			fence := "```"
			for strings.Contains(c.Quote, fence) {
				fence += "`"
			}
			fmt.Fprintf(&sb, "%sdiff\n%s\n%s\n", fence, c.Quote, fence)
		}
		fmt.Fprintf(&sb, "Comment: %s\n", c.Text)
	}
	note := fmt.Sprintf("%d comment(s) sent as one message", len(a.diffComments))
	if stale > 0 {
		note += fmt.Sprintf(" · the diff had changed under %d: the lines originally quoted were sent", stale)
	}
	a.diffComments = nil
	if running {
		a.Steer(sb.String())
		return cmdresult.Result{Notes: []string{note + " · steering the running turn"}}
	}
	a.AddContext(sb.String())
	return cmdresult.Result{Notes: []string{note}, Handover: DiffRevisePrompt}
}

const diffTimeout = 10 * time.Second

// diffQuote is the diff lines for lines from..to of path's new side, or
// the whole removal when from is 0, which only a deleted file takes.
func (a *Agent) diffQuote(ctx context.Context, path string, from, to int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, diffTimeout)
	defer cancel()
	root := a.planRoot()
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("%s: name a file inside the project", path)
	}
	args := append([]string{"diff", "HEAD"}, gitx.PatchFormat...)
	// The path is a name, not a pattern: [id].tsx also names d.tsx.
	env := []string{gitx.LiteralPaths}
	out, err := gitx.RunBytes(ctx, root, env, append(args, "--", path)...)
	patch := string(out)
	if _, untracked := gitx.RunBytes(ctx, root, env, "ls-files", "--error-unmatch", "--", path); err != nil || patch == "" && untracked != nil {
		// Untracked, or nothing committed yet: every line is new.
		data, rerr := os.ReadFile(filepath.Join(root, path))
		if rerr != nil {
			return "", fmt.Errorf("%s is not in the diff", path)
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		patch = fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s\n", len(lines), strings.Join(lines, "\n+"))
	}
	if patch == "" {
		return "", fmt.Errorf("%s is unchanged: there is no diff to comment on", path)
	}
	if from == 0 {
		if strings.Contains(patch, "\ndeleted file mode ") {
			return "", nil
		}
		return "", fmt.Errorf("name a line: /diff comment %s:<line> <text> (/diff %s shows the numbers)", path, path)
	}
	var quote []string
	sawFrom, sawTo := false, false
	for _, l := range NumberDiff(patch) {
		if l.New >= from && l.New <= to {
			quote = append(quote, l.Text)
			if l.Text[0] != '-' {
				sawFrom = sawFrom || l.New == from
				sawTo = sawTo || l.New == to
			}
		}
	}
	if !sawFrom || !sawTo {
		return "", fmt.Errorf("%s:%d-%d is not all part of the diff (/diff %s shows the lines that are)", path, from, to, path)
	}
	return strings.Join(quote, "\n"), nil
}

// DiffLine is one line of a patch's hunks. New is its number on the new
// side; a removed line carries the number of the line that follows it.
type DiffLine struct {
	New  int
	Text string // with its +, - or space
}

// NumberDiff numbers the hunk lines of a single file's patch.
func NumberDiff(patch string) []DiffLine {
	var out []DiffLine
	n := 0
	in := false
	for _, l := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		if strings.HasPrefix(l, "@@") {
			// @@ -a,b +c,d @@
			_, plus, ok := strings.Cut(l, "+")
			end := strings.IndexAny(plus, ", ")
			if !ok || end < 0 {
				in = false
				continue
			}
			n, _ = strconv.Atoi(plus[:end])
			// A hunk with no new lines names the line before it.
			if rest, _, _ := strings.Cut(plus, " "); strings.HasSuffix(rest, ",0") {
				n++
			}
			in = true
			continue
		}
		if !in || l == "" || l[0] != '+' && l[0] != '-' && l[0] != ' ' {
			continue
		}
		out = append(out, DiffLine{New: n, Text: l})
		if l[0] != '-' {
			n++
		}
	}
	return out
}
