package tui

import (
	"crypto/rand"
	"encoding/hex"
	"hash/fnv"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Hyperlinks in the transcript. A URL the model or a tool printed is
// wrapped in an OSC 8 hyperlink, so a terminal that supports them opens
// it on a click (ctrl+click in most, since the interface has the mouse).
//
// Every frame goes through textfmt.StripUnsafeANSI, which drops OSC 8
// along with every other sequence that is not colour: a link in a file
// the model read could otherwise point anywhere under any text. So the
// links are added after the text is on screen, never taken from it: the
// scroller wraps the URLs it can see in the lines it draws, and the frame
// filter keeps only links carrying linkNonce, a random value drawn when
// the process starts that nothing the model writes can know. The URL in
// a kept link is checked again there (safeLinkURL), so even a forged one
// could not carry another escape inside it.

// linkNonce marks the hyperlinks this process wrote.
var linkNonce = func() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails on the supported platforms (Go 1.24+)
	return hex.EncodeToString(b)
}()

const linkClose = "\x1b]8;;\x1b\\"

// linkOpen starts a hyperlink to target. The id is the same for every
// piece of one URL, so a terminal that underlines a link on hover
// underlines all of a URL broken across lines at once.
func linkOpen(target string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(target))
	return "\x1b]8;id=" + linkNonce + "-" + strconv.FormatUint(uint64(h.Sum32()), 16) + ";" + target + "\x1b\\"
}

// keepLink is the frame filter's exception: a link this process opened,
// to a URL that is still safe, or the sequence that closes a link. A
// stray close from anywhere else is harmless; at worst it ends one of
// ours early.
func keepLink(seq string) bool {
	if seq == linkClose {
		return true
	}
	head := "\x1b]8;id=" + linkNonce + "-"
	if !strings.HasPrefix(seq, head) || !strings.HasSuffix(seq, "\x1b\\") {
		return false
	}
	body := seq[len(head) : len(seq)-2]
	j := strings.IndexByte(body, ';')
	if j <= 0 {
		return false
	}
	if _, err := strconv.ParseUint(body[:j], 16, 32); err != nil {
		return false
	}
	return safeLinkURL(body[j+1:])
}

// urlRe finds URLs in visible text: the schemes a click may open and the
// characters a URL is written with. Anything else, a space, a box rule,
// a quote, ends one.
var urlRe = regexp.MustCompile(`(?:https?|file)://[A-Za-z0-9\-._~:/?#\[\]@!$&()*+,;=%]+`)

// trimURL drops the punctuation that ends the sentence a URL is in
// rather than the URL: "see https://go.dev." and "(https://go.dev)". A
// closing bracket stays when the URL opened one itself, as Wikipedia's
// do.
func trimURL(u string) string {
	for u != "" {
		c := u[len(u)-1]
		switch {
		case strings.IndexByte(".,;:!?*", c) >= 0:
		case c == ')' && strings.Count(u, ")") > strings.Count(u, "("):
		case c == ']' && strings.Count(u, "]") > strings.Count(u, "["):
		default:
			return u
		}
		u = u[:len(u)-1]
	}
	return u
}

// safeLinkURL reports whether target may go into a hyperlink: a web or
// file URL, printable ASCII only, so nothing in it can end the sequence
// or start another, and short enough for every terminal to keep.
func safeLinkURL(target string) bool {
	if target == "" || len(target) > 2048 {
		return false
	}
	for i := 0; i < len(target); i++ {
		if c := target[i]; c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return u.Host != ""
	case "file":
		return u.Path != ""
	}
	return false
}

// linkSources are the URLs written in an entry's own text, read once per
// version of it.
func (e *entry) linkSources() []string {
	key := len(e.text) + len(e.output) + e.input.Len() + 1
	if e.linksFor == key {
		return e.links
	}
	e.links, e.linksFor = nil, key
	seen := map[string]bool{}
	for _, s := range []string{e.text, e.input.String(), e.output} {
		for _, u := range urlRe.FindAllString(s, -1) {
			if u = trimURL(u); !seen[u] {
				seen[u] = true
				e.links = append(e.links, u)
			}
		}
	}
	return e.links
}

// linkSpan is a hyperlink on one line: display columns from..to, and
// where it goes.
type linkSpan struct {
	from, to int
	url      string
}

// maxLinkChain is how many lines up a broken URL is followed. A URL
// longer than that many lines is not one anybody clicks.
const maxLinkChain = 8

// lineLinks are the hyperlinks on line i of the transcript. A URL is
// linked where it is seen, and to the whole of it: glamour breaks a long
// URL at its hyphens and fitWidth at the window's edge, so a line may
// hold only the start of one, or a piece from its middle. The URLs in
// the entry's own text say what the whole was.
func (m *model) lineLinks(i int) []linkSpan {
	lines := m.viewport.lines
	if i < 0 || i >= len(lines) {
		return nil
	}
	text := ansi.Strip(lines[i])
	var srcs []string
	loaded := false
	sources := func() []string {
		if !loaded {
			loaded = true
			if e := m.transcript.entryAt(i); e != nil {
				srcs = e.linkSources()
			}
		}
		return srcs
	}
	var spans []linkSpan
	if sp, ok := continuedLink(lines, i, text, sources); ok {
		spans = append(spans, sp)
	}
	for _, loc := range urlRe.FindAllStringIndex(text, -1) {
		shown := trimURL(text[loc[0]:loc[1]])
		target := wholeURL(shown, sources())
		if !safeLinkURL(target) {
			continue
		}
		from := ansi.StringWidth(text[:loc[0]])
		spans = append(spans, linkSpan{from: from, to: from + len(shown), url: target})
	}
	return spans
}

// wholeURL is the URL of the entry's text that shown is the start of, or
// shown itself.
func wholeURL(shown string, srcs []string) string {
	for _, s := range srcs {
		if s == shown {
			return s
		}
	}
	for _, s := range srcs {
		if strings.HasPrefix(s, shown) {
			return s
		}
	}
	return shown
}

func isURLByte(c byte) bool {
	return c < 0x80 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~:/?#[]@!$&()*+,;=%", c) >= 0)
}

// firstRun and lastRun are the byte range of the first and the last run
// of URL characters on a line, -1 when it has none.
func firstRun(s string) (int, int) {
	i := 0
	for i < len(s) && !isURLByte(s[i]) {
		i++
	}
	if i == len(s) {
		return -1, -1
	}
	j := i
	for j < len(s) && isURLByte(s[j]) {
		j++
	}
	return i, j
}

func lastRun(s string) (int, int) {
	j := len(s)
	for j > 0 && !isURLByte(s[j-1]) {
		j--
	}
	if j == 0 {
		return -1, -1
	}
	i := j
	for i > 0 && isURLByte(s[i-1]) {
		i--
	}
	return i, j
}

// continuedLink links the first piece of line i when it carries on a URL
// broken on the lines above. The lines above must end in that URL, each
// with nothing after it, and the URL put back together must be one the
// entry's text holds: without that, a word under a URL that happened to
// end a line would be taken for the rest of it.
func continuedLink(lines []string, i int, text string, sources func() []string) (linkSpan, bool) {
	start, end := firstRun(text)
	if start < 0 || i == 0 {
		return linkSpan{}, false
	}
	run := text[start:end]
	if strings.Contains(run, "://") {
		return linkSpan{}, false // a URL of its own
	}
	head := ""
	found := false
	for j := i - 1; j >= 0 && j >= i-maxLinkChain && !found; j-- {
		above := ansi.Strip(lines[j])
		ps, pe := lastRun(above)
		if ps < 0 || strings.TrimRight(above[pe:], " ") != "" {
			return linkSpan{}, false
		}
		piece := above[ps:pe]
		if locs := urlRe.FindAllStringIndex(piece, -1); len(locs) > 0 {
			last := locs[len(locs)-1]
			if last[1] != len(piece) {
				return linkSpan{}, false
			}
			head = piece[last[0]:] + head
			found = true
			break
		}
		// A line holding nothing but a piece is the middle of the URL.
		if fs, _ := firstRun(above); fs != ps {
			return linkSpan{}, false
		}
		head = piece + head
	}
	if !found {
		return linkSpan{}, false
	}
	for _, src := range sources() {
		if len(src) <= len(head) || !strings.HasPrefix(src, head) {
			continue
		}
		rest := src[len(head):]
		k := 0
		for k < len(rest) && k < len(run) && rest[k] == run[k] {
			k++
		}
		// The piece must be the URL's, all of it, bar the punctuation
		// of the sentence it ends.
		if k == 0 || (k < len(run) && trimURL(run) != run[:k]) {
			continue
		}
		if !safeLinkURL(src) {
			return linkSpan{}, false
		}
		from := ansi.StringWidth(text[:start])
		return linkSpan{from: from, to: from + k, url: src}, true
	}
	return linkSpan{}, false
}

// decorateLinks wraps the given spans of a styled line in hyperlinks,
// leaving its styling where it was.
func decorateLinks(line string, spans []linkSpan) string {
	if len(spans) == 0 {
		return line
	}
	sort.Slice(spans, func(a, b int) bool { return spans[a].from < spans[b].from })
	var b strings.Builder
	b.Grow(len(line) + len(spans)*(len(linkClose)+64))
	col, k, open := 0, 0, false
	state := byte(ansi.NormalState)
	for i := 0; i < len(line); {
		seq, w, n, st := ansi.DecodeSequence(line[i:], state, nil)
		state = st
		if n <= 0 {
			b.WriteString(line[i:])
			break
		}
		if w > 0 {
			if open && col >= spans[k].to {
				b.WriteString(linkClose)
				open = false
				k++
			}
			for !open && k < len(spans) && col >= spans[k].to {
				k++
			}
			if !open && k < len(spans) && col >= spans[k].from {
				b.WriteString(linkOpen(spans[k].url))
				open = true
			}
			col += w
		}
		b.WriteString(seq)
		i += n
	}
	if open {
		b.WriteString(linkClose)
	}
	return b.String()
}

// linkLine is the scroller's decoration: line i with its URLs linked.
func (m *model) linkLine(i int, line string) string {
	return decorateLinks(line, m.lineLinks(i))
}
