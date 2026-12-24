// Searching saved sessions: what /search reads. The store itself is in
// session.go; nothing here writes.
package session

import (
	"errors"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/llm"
)

// Hit is one search match in a saved session.
type Hit struct {
	Info    Info
	Role    llm.Role
	Snippet string
	Matches int
	// Turn is the turn the match is in (1-based), 0 when the log does
	// not say.
	Turn int
}

// Search scans every session (all directories when cwd is "") for
// messages containing every word of the query, case-insensitively, and
// returns the best snippet per session, newest first.
func Search(dir, cwd, query string, limit int) ([]Hit, error) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		s, msgs, err := Open(dir, strings.TrimSuffix(e.Name(), ".jsonl"))
		if err != nil || (cwd != "" && !SameDir(s.Meta.Cwd, cwd)) {
			continue
		}
		var best Hit
		for _, ev := range s.Events() {
			m := ev.Message
			if m == nil {
				continue
			}
			for _, b := range m.Blocks {
				if b.Type != llm.BlockText && b.Type != llm.BlockToolResult {
					continue
				}
				low := strings.ToLower(b.Text)
				n := 0
				first := -1
				for _, w := range words {
					i := strings.Index(low, w)
					if i < 0 {
						n = 0
						break
					}
					n++
					if first < 0 || i < first {
						first = i
					}
				}
				if n == 0 {
					continue
				}
				score := n
				if b.Type == llm.BlockText {
					score++ // conversation beats tool output
				}
				if score > best.Matches {
					best = Hit{Role: m.Role, Snippet: snippetAround(b.Text, first), Matches: score, Turn: ev.Turn}
				}
			}
		}
		if best.Matches == 0 {
			continue
		}
		best.Info = Info{Meta: s.Meta, Messages: len(msgs)}
		hits = append(hits, best)
	}
	sort.Slice(hits, func(i, j int) bool { return newer(hits[i].Info.Meta, hits[j].Info.Meta) })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// ConversationText is what was said in a conversation, for searching it:
// the text the person typed and the assistant's replies, joined by
// newlines. Tool calls and their output, thinking, and text the harness
// wrote into the user role (notes, the repository map) are left out, so
// a search for a word finds the conversations that talked about it rather
// than every one that happened to read a file containing it. The result
// is cut at limit bytes, on a rune boundary, so a long session costs a
// bounded amount to hold and to scan.
func ConversationText(msgs []llm.Message, limit int) string {
	var sb strings.Builder
	full := false
	add := func(t string) {
		if t = strings.TrimSpace(t); t == "" || full {
			return
		}
		sep := ""
		if sb.Len() > 0 {
			sep = "\n"
		}
		room := limit - sb.Len() - len(sep)
		if len(t) > room {
			full = true
			for room > 0 && !utf8.RuneStart(t[room]) {
				room--
			}
			if room <= 0 {
				return
			}
			t = t[:room]
		}
		sb.WriteString(sep)
		sb.WriteString(t)
	}
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant && !RealUser(m) {
			continue
		}
		for _, b := range m.Blocks {
			if b.Type != llm.BlockText || b.Synthetic || strings.HasPrefix(b.Text, "[repository map:") {
				continue
			}
			add(b.Text)
		}
		if full {
			break
		}
	}
	return sb.String()
}

// ConversationTexts reads the conversation text (see ConversationText)
// of each session id in dir, one parse per file, keyed by id. A session
// that cannot be read is left out rather than failing the rest: the
// caller is a search that can still match it on its title.
func ConversationTexts(dir string, ids []string, limit int) map[string]string {
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		path, err := pathOf(dir, id)
		if err != nil {
			continue
		}
		_, msgs, _, err := open(path, id, nil)
		if err != nil {
			continue
		}
		out[id] = ConversationText(msgs, limit)
	}
	return out
}

// Snippet is the line of text around the first place word (lowercase)
// appears in it, clipped for a one-line display; "" when it is not there.
func Snippet(text, word string) string {
	if word == "" {
		return ""
	}
	i := strings.Index(strings.ToLower(text), word)
	if i < 0 {
		return ""
	}
	return snippetAround(text, i)
}

// snippetAround returns the line of text around byte offset at, which the
// caller found in a lowercased copy of it.
//
// Lowercasing is not length-preserving: Ⱥ and Ⱦ each gain a byte, so a
// message containing one puts the offset past the end of the original and
// every slice below panics. The offset is therefore clamped and pulled
// back to a rune boundary before anything is cut with it — a snippet a
// couple of bytes off centre beats taking the whole search down.
func snippetAround(text string, at int) string {
	if at > len(text) {
		at = len(text)
	}
	if at < 0 {
		at = 0
	}
	for at > 0 && at < len(text) && !utf8.RuneStart(text[at]) {
		at--
	}
	start := strings.LastIndexByte(text[:at], '\n') + 1
	end := strings.IndexByte(text[at:], '\n')
	if end < 0 {
		end = len(text)
	} else {
		end += at
	}
	line := strings.TrimSpace(text[start:end])
	if len(line) > 120 {
		from := at - start - 40
		if from < 0 {
			from = 0
		}
		if from+120 > len(line) {
			from = len(line) - 120
		}
		to := from + 120
		for from > 0 && !utf8.RuneStart(line[from]) {
			from--
		}
		for to < len(line) && !utf8.RuneStart(line[to]) {
			to++
		}
		line = "…" + line[from:to] + "…"
	}
	return line
}
