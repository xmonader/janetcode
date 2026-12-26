package prompt

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/imgfit"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// MaxMentionBytes caps how much of one @file is attached to a prompt.
const MaxMentionBytes = 100 << 10

// MaxImageBytes caps an attached image (providers reject larger ones).
const MaxImageBytes = imgfit.MaxBytes

// maxImageRead caps the raw file read for an image.
const maxImageRead = 50 << 20

// Attachment is one @path that was found and attached to a prompt.
type Attachment struct {
	Path string // as typed, relative to cwd
	Size int64
	Dir  bool
	// Image attachments are not inlined in the text; the caller sends them
	// as image blocks. MediaType and Data (base64) are set for them.
	MediaType string
	Data      string
}

// Image reports whether the attachment is an image.
func (a Attachment) Image() bool { return a.MediaType != "" }

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

// ImageBlocks converts the image attachments to llm blocks.
func ImageBlocks(atts []Attachment) []llm.Block {
	var out []llm.Block
	for _, a := range atts {
		if a.Image() {
			out = append(out, llm.Block{Type: llm.BlockImage, MediaType: a.MediaType, Data: a.Data})
		}
	}
	return out
}

// ExpandMentions attaches the contents of every "@path" in text that names
// an existing file or directory under cwd. The user's text is left as typed;
// attachments follow it in <attached> blocks so the model sees both.
func ExpandMentions(cwd, text string) (string, []Attachment) {
	var (
		out  strings.Builder
		atts []Attachment
		seen = map[string]bool{}
	)
	for _, m := range mentionPaths(text) {
		if seen[m] {
			continue
		}
		full := m
		if !filepath.IsAbs(full) {
			full = filepath.Join(cwd, m)
		}
		fi, err := os.Stat(full)
		if err != nil {
			continue
		}
		seen[m] = true
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			// Opening a FIFO blocks until something writes to it, and a
			// device can stream forever: neither is read.
			fmt.Fprintf(&out, "\n\n<attached path=%q>\n(not a regular file: not read)\n</attached>", m)
			atts = append(atts, Attachment{Path: m})
			continue
		}
		if mt, ok := imageTypes[strings.ToLower(filepath.Ext(m))]; ok && !fi.IsDir() {
			var data []byte
			var err error
			if fi.Size() > maxImageRead {
				err = fmt.Errorf("%d bytes exceeds the %d MB read limit", fi.Size(), maxImageRead>>20)
			} else if data, err = os.ReadFile(full); err == nil {
				var om string
				if data, om, err = imgfit.Fit(data, mt); err == nil {
					mt = om
				}
			}
			if err != nil {
				fmt.Fprintf(&out, "\n\n<attached path=%q>\n(image not attached: %s)\n</attached>", m, imageProblem(err))
				atts = append(atts, Attachment{Path: m, Size: fi.Size()})
				continue
			}
			atts = append(atts, Attachment{Path: m, Size: fi.Size(), MediaType: mt, Data: base64.StdEncoding.EncodeToString(data)})
			continue
		}
		atts = append(atts, Attachment{Path: m, Size: fi.Size(), Dir: fi.IsDir()})
		fmt.Fprintf(&out, "\n\n<attached path=%q>\n%s\n</attached>", m, attachmentBody(full, fi))
	}
	if len(atts) == 0 {
		return text, nil
	}
	return text + out.String(), atts
}

func imageProblem(err error) string {
	if errors.Is(err, imgfit.ErrTooLarge) {
		return fmt.Sprintf("exceeds the %d MB limit and could not be shrunk; crop or convert it", MaxImageBytes>>20)
	}
	return err.Error()
}

func attachmentBody(full string, fi os.FileInfo) string {
	if fi.IsDir() {
		entries, err := os.ReadDir(full)
		if err != nil {
			return "(unreadable directory: " + err.Error() + ")"
		}
		var names []string
		for _, e := range entries {
			n := e.Name()
			if e.IsDir() {
				n += "/"
			}
			names = append(names, n)
		}
		if len(names) > 200 {
			names = append(names[:200], fmt.Sprintf("… %d more entries", len(names)-200))
		}
		return strings.Join(names, "\n")
	}
	f, err := os.Open(full)
	if err != nil {
		return "(unreadable: " + err.Error() + ")"
	}
	defer f.Close()
	// One Read may return fewer bytes than are there (a network file
	// system, a file still being written), so read up to the cap in full.
	buf, err := io.ReadAll(io.LimitReader(f, MaxMentionBytes+1))
	if err != nil {
		return "(unreadable: " + err.Error() + ")"
	}
	n := len(buf)
	if bytes.IndexByte(buf, 0) >= 0 {
		return fmt.Sprintf("(binary file, %d bytes)", fi.Size())
	}
	if n > MaxMentionBytes {
		return textfmt.CutBytes(string(buf), MaxMentionBytes) + fmt.Sprintf("\n… truncated, %d bytes total", fi.Size())
	}
	return string(buf)
}

// mentionPaths returns the paths named by @tokens in text, in order. A
// mention starts at an "@" that opens a word and runs to the next space,
// less trailing punctuation; a path with a space in it is written quoted,
// @"my notes.md", which is how completion inserts one. What a prompt quotes
// is not the user naming a file, so none is read from it (OwnWords).
func mentionPaths(text string) []string {
	text = OwnWords(text)
	var paths []string
	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		if r, _ := utf8.DecodeLastRuneInString(text[:i]); i > 0 && !unicode.IsSpace(r) {
			continue
		}
		rest := text[i+1:]
		if strings.HasPrefix(rest, `"`) {
			if j := strings.IndexByte(rest[1:], '"'); j > 0 && !strings.Contains(rest[1:1+j], "\n") {
				paths = append(paths, rest[1:1+j])
				i += 2 + j
				continue
			}
			// An unclosed quote: read the rest of the word bare.
			rest, i = rest[1:], i+1
		}
		end := strings.IndexFunc(rest, unicode.IsSpace)
		if end < 0 {
			end = len(rest)
		}
		if p := strings.TrimRight(rest[:end], ",.:;!?)]}'\"`"); p != "" {
			paths = append(paths, p)
		}
		i += end
	}
	return paths
}

// OwnWords is text without what it quotes: closed code fences and "> "
// lines. Tool output, a log or a web page put there may name any file or
// say anything, and that is not the user saying it. A fence never closed is
// taken as the user's own.
func OwnWords(text string) string {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") && !strings.Contains(text, ">") {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	var out strings.Builder
	for i := 0; i < len(lines); i++ {
		mark, n, _ := fenceLine(lines[i])
		if n > 0 {
			end := i + 1
			for ; end < len(lines); end++ {
				if m, k, bare := fenceLine(lines[end]); m == mark && k >= n && bare {
					break
				}
			}
			if end < len(lines) {
				out.WriteByte('\n')
				i = end
				continue
			}
		}
		if strings.HasPrefix(strings.TrimLeft(lines[i], " "), ">") {
			out.WriteByte('\n')
			continue
		}
		out.WriteString(lines[i])
	}
	return out.String()
}

// fenceLine reads a line that opens or closes a code fence: its character,
// how many of them, and whether nothing follows (only such a line closes).
func fenceLine(line string) (mark byte, n int, bare bool) {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 || s == "" || s[0] != '`' && s[0] != '~' {
		return 0, 0, false
	}
	rest := strings.TrimLeft(s, s[:1])
	if n = len(s) - len(rest); n < 3 || s[0] == '`' && strings.Contains(rest, "`") {
		return 0, 0, false
	}
	return s[0], n, strings.TrimSpace(rest) == ""
}

// Mention is the @token that names path: bare when it can be, quoted
// when the path has a space in it. ok is false for a path no mention can
// name (one with a quote or a line break in it).
func Mention(path string) (token string, ok bool) {
	if path == "" || strings.ContainsAny(path, "\"\n\r") {
		return "", false
	}
	if strings.IndexFunc(path, unicode.IsSpace) >= 0 {
		return `@"` + path + `"`, true
	}
	return "@" + path, true
}

// MentionAtEnd finds an @mention being typed at the end of v: the partial
// path typed so far, the byte offset where the mention starts, and
// whether it was opened with a quote. A closed quoted mention is finished
// and does not count.
func MentionAtEnd(v string) (partial string, start int, quoted, ok bool) {
	if q := strings.LastIndex(v, `@"`); q >= 0 {
		r, _ := utf8.DecodeLastRuneInString(v[:q])
		tail := v[q+2:]
		if (q == 0 || unicode.IsSpace(r)) && !strings.ContainsAny(tail, "\"\n") {
			return tail, q, true, true
		}
	}
	i := strings.LastIndexFunc(v, unicode.IsSpace)
	word := v[i+1:]
	if i >= 0 {
		_, size := utf8.DecodeRuneInString(v[i:])
		word = v[i+size:]
	}
	if !strings.HasPrefix(word, "@") || strings.HasPrefix(word, `@"`) {
		return "", 0, false, false
	}
	return word[1:], len(v) - len(word), false, true
}

// CompletePath lists what could complete the partial path typed after an @:
// first the entries of the directory it names that start with it, then
// matches from anywhere under cwd (see searchFiles). Directories end with
// "/". Hidden entries are offered only when the prefix asks for them.
func CompletePath(cwd, partial string) []string {
	out := listDir(cwd, partial)
	for _, p := range searchFiles(cwd, partial) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// listDir is the prefix match within one directory.
func listDir(cwd, partial string) []string {
	dir, base := filepath.Split(partial)
	root := filepath.Join(cwd, dir)
	if filepath.IsAbs(partial) {
		root = dir
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) {
			continue
		}
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if name == "node_modules" && base == "" {
			continue
		}
		if e.IsDir() {
			name += "/"
		}
		out = append(out, dir+name)
	}
	sort.Strings(out)
	return out
}

// Paths are the paths of the attachments, as typed.
func Paths(atts []Attachment) []string {
	out := make([]string, 0, len(atts))
	for _, a := range atts {
		out = append(out, a.Path)
	}
	return out
}
