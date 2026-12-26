package tui

// What /diff view reads from git and the work tree. All of it runs in
// commands, off the UI goroutine: a large repository or a slow disk must
// not stop the window from drawing or taking q.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/gitx"
	"github.com/xmonader/janetcode/internal/secret"
)

const (
	// dvMaxBytes is how much of one file's patch, or of one new file, is
	// read: git can print more than the process should hold.
	dvMaxBytes = 4 << 20
	// dvMaxLine is how much of one line is kept: a minified file is one
	// line of megabytes, and every frame measures what it draws.
	dvMaxLine = 2000
	// dvMaxLines is how many lines of one patch become rows.
	dvMaxLines = 50000
)

// dvFile is one row of the file list. Paths are relative to the top of
// the repository.
type dvFile struct {
	path, old string // old is set for a rename or a copy
	status    byte   // M A D R C T U, or ? for untracked
	add, del  int
	binary    bool
}

// dvBody is one file's diff, ready to draw.
type dvBody struct {
	hunks []dvHunk
	note  string // said above the hunks, or instead of them
	hash  string // changes when the diff does, for the reviewed marks
	cut   bool   // only the start of it was read
}

// dvHunk is one hunk: as git printed it (raw, which /diff revert gives
// back to git) and as it is drawn, sanitised and with secrets redacted.
type dvHunk struct {
	raw, head string
	diffHunk
	old, new []int // each line's numbers, see dvNumbers
	del, add int   // the one pair whose words are compared
	paired   bool
}

// capped runs git in dir and returns at most dvMaxBytes of its output,
// saying whether there was more. The process is stopped there rather than
// left to print the rest.
func capped(ctx context.Context, dir string, args ...string) (out []byte, cut bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitx.LiteralPaths)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	out, err = io.ReadAll(io.LimitReader(pipe, dvMaxBytes+1))
	if len(out) > dvMaxBytes {
		cancel()
		_ = cmd.Wait()
		return out[:bytes.LastIndexByte(out[:dvMaxBytes], '\n')+1], true, nil
	}
	if werr := cmd.Wait(); werr != nil {
		return nil, false, errors.New(strings.TrimSpace(stderr.String() + " " + werr.Error()))
	}
	return out, false, err
}

// dvRepo is the top of the repository dir is in, and dir's path below it
// ("" or ending in a slash).
func dvRepo(ctx context.Context, dir string) (top, sub string, err error) {
	out, err := gitx.Run(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", errors.New("/diff needs a git repository")
	}
	sub, err = gitx.Run(ctx, dir, nil, "rev-parse", "--show-prefix")
	if err != nil {
		return "", "", errors.New(gitx.Detail(err))
	}
	return out, sub, nil
}

// dvHeadTree is what the work tree is compared with by default: HEAD, or the
// empty tree in a repository with no commit yet.
func dvHeadTree(ctx context.Context, top string) (string, error) {
	if gitx.CommitExists(ctx, top, "HEAD") == nil {
		return "HEAD", nil
	}
	return gitx.EmptyTree(ctx, top)
}

// dvMergeBase is the commit HEAD and base last shared. base is a name the
// user typed: one that starts with a dash would be read as an option, and
// only the object id rev-parse gives back goes to the next command.
func dvMergeBase(ctx context.Context, top, base string) (string, error) {
	if strings.HasPrefix(base, "-") {
		return "", fmt.Errorf("%s: not a branch or commit", base)
	}
	id, err := gitx.Run(ctx, top, nil, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s: not a branch or commit here", base)
	}
	mb, err := gitx.Run(ctx, top, nil, "merge-base", id, "HEAD")
	if err != nil {
		return "", fmt.Errorf("%s shares no history with HEAD", base)
	}
	return mb, nil
}

// dvFiles lists what differs between from and the work tree, the
// untracked files included.
func dvFiles(ctx context.Context, top, from string) ([]dvFile, error) {
	out, err := gitx.RunBytes(ctx, top, nil, "diff", "--raw", "--numstat", "-z", "-M", "--no-ext-diff", "--no-textconv", from, "--")
	if err != nil {
		return nil, errors.New(gitx.Detail(err))
	}
	files := parseRawNumstat(string(out))
	out, err = gitx.RunBytes(ctx, top, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, errors.New(gitx.Detail(err))
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		f := dvFile{path: p, status: '?'}
		f.add, f.binary = newLineCount(filepath.Join(top, p))
		files = append(files, f)
	}
	return files, nil
}

// parseRawNumstat reads `git diff --raw --numstat -z`: the raw records
// (":modes shas S\0path\0", two paths for a rename) and then the counts
// ("add\tdel\tpath\0", or "add\tdel\t\0old\0new\0").
func parseRawNumstat(s string) []dvFile {
	f := strings.Split(s, "\x00")
	var files []dvFile
	at := map[string]int{}
	for i := 0; i < len(f); i++ {
		switch {
		case strings.HasPrefix(f[i], ":"):
			meta := strings.Fields(f[i])
			if len(meta) < 5 || i+1 >= len(f) {
				continue
			}
			file := dvFile{status: meta[4][0]}
			if (file.status == 'R' || file.status == 'C') && i+2 < len(f) {
				file.old, file.path, i = f[i+1], f[i+2], i+2
			} else {
				file.path, i = f[i+1], i+1
			}
			// A conflicted file is listed twice.
			if _, dup := at[file.path]; !dup {
				at[file.path] = len(files)
				files = append(files, file)
			}
		case strings.Count(f[i], "\t") >= 2:
			c := strings.SplitN(f[i], "\t", 3)
			path := c[2]
			if path == "" && i+2 < len(f) {
				path, i = f[i+2], i+2
			}
			if n, ok := at[path]; ok {
				if c[0] == "-" {
					files[n].binary = true
					continue
				}
				a, _ := strconv.Atoi(c[0])
				d, _ := strconv.Atoi(c[1])
				files[n].add, files[n].del = max(files[n].add, a), max(files[n].del, d)
			}
		}
	}
	return files
}

// readNew reads an untracked file, refusing what is not a regular file: a
// link may point anywhere, and a pipe never ends.
func readNew(path string) (data []byte, cut bool, note string) {
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, false, "cannot read: " + err.Error()
	case st.Mode()&os.ModeSymlink != 0:
		to, _ := os.Readlink(path)
		return nil, false, "symbolic link to " + to
	case !st.Mode().IsRegular():
		return nil, false, "not a regular file (a nested repository?)"
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, "cannot read: " + err.Error()
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, dvMaxBytes+1))
	if err != nil {
		return nil, false, "cannot read: " + err.Error()
	}
	if len(data) > dvMaxBytes {
		return data[:dvMaxBytes], true, ""
	}
	return data, false, ""
}

func newLineCount(path string) (n int, binary bool) {
	data, _, note := readNew(path)
	switch {
	case note != "":
		return 0, false
	case bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0:
		return 0, true
	}
	n = bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n, false
}

// dvLoad reads one file's diff.
func dvLoad(ctx context.Context, top, from string, f dvFile) (*dvBody, error) {
	var patch []byte
	var cut bool
	if f.status == '?' {
		data, more, note := readNew(filepath.Join(top, f.path))
		b := &dvBody{note: note, hash: digest(data, []byte(note))}
		switch {
		case note != "":
			return b, nil
		case bytes.IndexByte(data, 0) >= 0:
			b.note = "binary file"
			return b, nil
		case len(data) == 0:
			b.note = "empty new file"
			return b, nil
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		patch, cut = []byte(fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s\n", len(lines), strings.Join(lines, "\n+"))), more
	} else {
		args := append([]string{"diff", "-M"}, gitx.PatchFormat...)
		args = append(args, from, "--", f.path)
		if f.old != "" {
			args = append(args, f.old)
		}
		var err error
		if patch, cut, err = capped(ctx, top, args...); err != nil {
			return nil, err
		}
	}
	if end := lineEnd(patch, dvMaxLines); end < len(patch) {
		patch, cut = patch[:end], true
	}
	b := parseBody(string(patch), f)
	b.cut = cut
	b.hash = digest(patch, nil)
	if cut {
		// What was not read can change without the hash of what was.
		if st, err := os.Stat(filepath.Join(top, f.path)); err == nil {
			b.hash = digest(patch, []byte(fmt.Sprint(st.Size(), st.ModTime().UnixNano())))
		}
		b.note = fmt.Sprintf("too large to show whole: the first %d lines or %d MB follow", dvMaxLines, dvMaxBytes>>20)
	}
	return b, nil
}

// lineEnd is where the nth line of b ends, len(b) if there are fewer.
func lineEnd(b []byte, n int) int {
	end := 0
	for ; n > 0 && end < len(b); n-- {
		i := bytes.IndexByte(b[end:], '\n')
		if i < 0 {
			return len(b)
		}
		end += i + 1
	}
	return end
}

func digest(a, b []byte) string {
	h := sha256.New()
	h.Write(a)
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// parseBody splits a patch into hunks ready to draw, or says why there are
// none.
func parseBody(patch string, f dvFile) *dvBody {
	b := &dvBody{}
	// A file that changed type is two sections of one patch.
	var sections []string
	for patch != "" {
		i := strings.Index(patch, "\ndiff --git ")
		if i < 0 {
			sections, patch = append(sections, patch), ""
			continue
		}
		sections, patch = append(sections, patch[:i+1]), patch[i+1:]
	}
	var headers strings.Builder
	for _, s := range sections {
		header, hunks := splitPatch(s)
		headers.WriteString(header)
		for _, raw := range hunks {
			parsed, ok := parseUnifiedDiff(raw)
			if !ok {
				continue
			}
			h := dvHunk{raw: raw, head: clean(firstLineOf(raw)), diffHunk: parsed[0]}
			redactHunk(h.lines)
			h.old, h.new = dvNumbers(h.diffHunk)
			h.del, h.add, h.paired = h.changePair()
			b.hunks = append(b.hunks, h)
		}
	}
	head := headers.String()
	var notes []string
	if f.old != "" {
		notes = append(notes, "renamed from "+clean(f.old))
	}
	if strings.Contains(head, "\nold mode ") {
		notes = append(notes, "file mode changed")
	}
	switch {
	case strings.Contains(head, "\nBinary files ") || strings.Contains(head, "\nGIT binary patch"):
		notes = append(notes, "binary file")
	case len(b.hunks) == 0 && f.old != "":
		notes = append(notes, "no content changes")
	case len(b.hunks) == 0:
		notes = append(notes, "no text to show")
	}
	b.note = strings.Join(notes, " · ")
	return b
}

// clean makes a line of a file, or a path, safe to draw: valid UTF-8, no
// escapes or controls, tabs as the columns they take, and not megabytes.
func clean(s string) string {
	cut := len(s) > dvMaxLine
	if cut {
		n := dvMaxLine
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	s = displayText(strings.ToValidUTF8(strings.TrimRight(s, "\r"), "\uFFFD"))
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\t", tabStop), "\n", " ")
	if cut {
		s += "…"
	}
	return s
}

// redactHunk cleans a hunk's lines and hides what looks like a secret. A
// private key is a block of lines, so it is followed from its first line.
func redactHunk(lines []diffLine) {
	inKey := false
	for i := range lines {
		t := clean(lines[i].text)
		begins := strings.Contains(t, "-----BEGIN ") && strings.Contains(t, "PRIVATE KEY")
		ends := strings.Contains(t, "-----END ") && strings.Contains(t, "PRIVATE KEY")
		switch {
		case inKey && !ends:
			t = secret.Placeholder
		default:
			t, _ = secret.Redact(t)
		}
		inKey = (inKey || begins) && !ends
		lines[i].text = t
	}
}
