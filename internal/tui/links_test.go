package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
)

const longURL = "https://example.com/a-very-long-path/with-many-hyphens-in-it/and-more-segments/that-go-on-and-on-and-on/index.html?q=1"

// reply puts an assistant message in the transcript and lays it out.
func reply(h *harness, text string) {
	h.m.transcript.apply(agent.Event{Kind: agent.EvText, Text: text})
	h.m.transcript.apply(agent.Event{Kind: agent.EvTextBlockDone})
	h.m.refresh(false)
}

// linkTargets are the URLs of the hyperlinks this process wrote into a
// frame, one per piece of text linked.
func linkTargets(frame string) []string {
	var out []string
	head := "\x1b]8;id=" + linkNonce + "-"
	for {
		i := strings.Index(frame, head)
		if i < 0 {
			return out
		}
		frame = frame[i+len(head):]
		j := strings.Index(frame, "\x1b\\")
		body := frame[:j]
		out = append(out, body[strings.IndexByte(body, ';')+1:])
		frame = frame[j:]
	}
}

// A URL in a reply is a hyperlink in the frame, every piece of one that
// glamour broke across lines pointing at the whole of it, and the
// sentence's full stop is not part of it.
func TestReplyURLsAreHyperlinks(t *testing.T) {
	h := newHarness(t)
	reply(h, "See "+longURL+" and [docs](https://go.dev/doc).\n\nNext para https://x.io.")
	v := h.m.View()
	got := linkTargets(v)
	pieces := 0
	for _, u := range got {
		if u == longURL {
			pieces++
		}
	}
	if pieces < 2 {
		t.Fatalf("the broken URL should be linked on each of its lines; links %q\n%s", got, plain(v))
	}
	for _, want := range []string{"https://go.dev/doc", "https://x.io"} {
		if !contains(got, want) {
			t.Fatalf("no link to %s in %q", want, got)
		}
	}
	// The text on screen is what it was: the links add no columns.
	if !strings.Contains(ansi.Strip(v), "Next para https://x.io.") {
		t.Fatalf("visible text changed:\n%s", ansi.Strip(v))
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// A hyperlink the model's text carries itself never reaches the terminal,
// nor does one that copies the shape of ours without the nonce. The
// renderers already neutralise escapes in the model's text, so the
// hostile line goes straight into the scroller here: the frame filter is
// the last line of defence and has to hold on its own.
func TestForgedHyperlinksAreStripped(t *testing.T) {
	h := newHarness(t)
	reply(h, "hello")
	forged := "\x1b]8;id=" + strings.Repeat("0", 16) + "-1;https://evil.example\x1b\\"
	h.m.viewport.lines = append(h.m.viewport.lines, "a \x1b]8;;https://evil.example\x1b\\click"+linkClose+" b "+forged+"here"+linkClose)
	h.m.viewport.GotoBottom()
	v := h.m.View()
	if !strings.Contains(ansi.Strip(v), "a click b here") {
		t.Fatalf("the hostile line is not on screen:\n%s", ansi.Strip(v))
	}
	if strings.Contains(v, "evil.example") {
		t.Fatalf("a forged link survived: %q", v)
	}
}

func TestKeepLink(t *testing.T) {
	for _, c := range []struct {
		seq  string
		want bool
	}{
		{linkOpen("https://go.dev/doc?a=1;b=2"), true},
		{linkOpen("file:///etc/hosts"), true},
		{linkClose, true},
		{linkOpen("javascript:alert(1)"), false},
		{linkOpen("https://"), false},
		{linkOpen("https://ok.example/\x7fx"), false},
		{"\x1b]8;id=" + strings.Repeat("a", 16) + "-1;https://go.dev\x1b\\", false},
		{"\x1b]8;id=" + linkNonce + "-zz;https://go.dev\x1b\\", false},
		{"\x1b]8;id=" + linkNonce + "-1;https://go.dev\x07", false},
		{"\x1b]52;c;aGk=\x1b\\", false},
	} {
		if got := keepLink(c.seq); got != c.want {
			t.Errorf("keepLink(%q) = %v, want %v", c.seq, got, c.want)
		}
	}
}

// Plain mode draws text and nothing else.
func TestPlainModeHasNoHyperlinks(t *testing.T) {
	opts := fakeOptions(t)
	opts.Plain = true
	h := newHarnessFor(t, opts)
	reply(h, "go to https://go.dev now")
	if v := h.m.View(); strings.Contains(v, "\x1b]8;") {
		t.Fatalf("plain mode wrote a hyperlink: %q", v)
	}
}

// A word under a URL that ended a line is not taken for the rest of it:
// the pieces put together must be a URL the entry's text holds.
func TestContinuationNeedsTheWholeURL(t *testing.T) {
	lines := []string{"  see https://go.dev/doc", "  nextword here"}
	srcs := func() []string { return []string{"https://go.dev/doc"} }
	if sp, ok := continuedLink(lines, 1, ansi.Strip(lines[1]), srcs); ok {
		t.Fatalf("linked %+v", sp)
	}
	lines = []string{"  see https://go.dev/do-", "  c/x, then"}
	srcs = func() []string { return []string{"https://go.dev/do-c/x"} }
	sp, ok := continuedLink(lines, 1, ansi.Strip(lines[1]), srcs)
	if !ok || sp.from != 2 || sp.to != 5 || sp.url != "https://go.dev/do-c/x" {
		t.Fatalf("continuation = %+v, %v", sp, ok)
	}
	// Something after the URL on the line above ends it there.
	lines = []string{"  https://go.dev/do- ok", "  c/x"}
	if _, ok := continuedLink(lines, 1, ansi.Strip(lines[1]), srcs); ok {
		t.Fatal("followed a URL that ended mid-line")
	}
}

func TestTrimURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://go.dev.":                         "https://go.dev",
		"https://go.dev),":                        "https://go.dev",
		"https://en.wikipedia.org/wiki/Go_(game)": "https://en.wikipedia.org/wiki/Go_(game)",
		"https://go.dev/x**":                      "https://go.dev/x",
	} {
		if got := trimURL(in); got != want {
			t.Errorf("trimURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Decorating keeps a styled line's text and its colours, and a link
// straddling a colour change is still one link.
func TestDecorateLinksKeepsStyling(t *testing.T) {
	line := "\x1b[31mab\x1b[0mcd\x1b[1mef\x1b[0m"
	got := decorateLinks(line, []linkSpan{{from: 1, to: 4, url: "https://go.dev"}})
	if ansi.Strip(got) != "abcdef" {
		t.Fatalf("text changed: %q", ansi.Strip(got))
	}
	want := "\x1b[31ma" + linkOpen("https://go.dev") + "b\x1b[0mcd\x1b[1m" + linkClose + "ef\x1b[0m"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// A link running to the end of the line is closed there.
	if got := decorateLinks("xy", []linkSpan{{from: 1, to: 2, url: "https://go.dev"}}); !strings.HasSuffix(got, linkClose) {
		t.Fatalf("unclosed: %q", got)
	}
}
