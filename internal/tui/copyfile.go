package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// replies is the answer to each prompt, oldest first: the last thing the
// model said before the user spoke again. What it said between tool calls
// on the way there is not counted, so "the reply before last" is the one
// the user remembers as that.
func (m *model) replies() []string {
	if m.opts.Agent == nil {
		return nil
	}
	var out []string
	last := ""
	for _, msg := range m.opts.Agent.MessagesSnapshot() {
		if msg.Role == llm.RoleAssistant {
			if t := strings.TrimSpace(msg.Text()); t != "" {
				last = t
			}
			continue
		}
		if last != "" && typedByUser(msg) {
			out, last = append(out, last), ""
		}
	}
	if last != "" {
		out = append(out, last)
	}
	return out
}

// typedByUser reports a message that is a new prompt, not tool results or
// something the harness wrote.
func typedByUser(msg llm.Message) bool {
	typed := false
	for _, b := range msg.Blocks {
		switch {
		case b.Type == llm.BlockToolResult:
			return false
		case b.Type == llm.BlockImage, b.Type == llm.BlockText && !harnessText(b):
			typed = true
		}
	}
	return typed
}

// copyReply copies the nth reply counted back from the last, which is 1.
func (m *model) copyReply(n int) {
	if n == 1 {
		m.copyLastReply()
		return
	}
	all := m.replies()
	if n > len(all) {
		m.transcript.errorf("there %s to copy; /copy takes 1 to %d", isAre(len(all), "reply", "replies"), max(len(all), 1))
		return
	}
	text := all[len(all)-n]
	m.copyOut(text, fmt.Sprintf("reply %d from the end (%d bytes)", n, len(text)))
}

func isAre(n int, one, many string) string {
	if n == 1 {
		return "is 1 " + one
	}
	return fmt.Sprintf("are %d %s", n, many)
}

// looksLikeFile tells "/copy out.md" from a mistyped word: a name has a
// dot or a slash in it.
func looksLikeFile(arg string) bool { return strings.ContainsAny(arg, "./"+string(filepath.Separator)) }

// writeReply writes the last reply to a file, resolved as /export
// resolves one. It never replaces a file that is there.
func (m *model) writeReply(path string) {
	text := m.lastReply()
	if text == "" {
		m.transcript.errorf("no assistant reply to copy")
		return
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(m.opts.Cwd, path)
	}
	err := writeNew(path, text+"\n")
	switch {
	case errors.Is(err, fs.ErrExist):
		m.transcript.errorf("%s already exists and was left as it is; name another file", sanitize(shortPath(path)))
	case err != nil:
		m.transcript.errorf("copy: %v", err)
	default:
		m.note(fmt.Sprintf("wrote the last reply (%d bytes) to %s", len(text)+1, sanitize(shortPath(path))))
	}
}

// writeNew creates path, and fails if anything is there already, a
// symlink included.
func writeNew(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Close())
}
