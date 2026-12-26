package tui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// OSC 7 tells the terminal the working directory, so a new tab or split
// opens where the session is working, after /cd and /worktree too. tmux
// reads the sequence itself, so it is written as it is, with no
// passthrough wrapping.

// reportCwd sends the session's directory to the terminal. Nothing is
// sent in plain mode, or under /ssh and /docker, where the directory is
// not one this terminal can open.
func (m *model) reportCwd() {
	if m.opts.Plain || m.term == nil || m.term.out == nil {
		return
	}
	if ws := m.opts.Workspace; ws != nil && !ws.Local() {
		return
	}
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	if u := cwdURL(host, m.opts.Cwd); u != "" {
		fmt.Fprintf(m.term.out, "\x1b]7;%s\x07", u)
	}
}

// cwdURL is dir as the file URL OSC 7 carries, percent-encoded so that no
// byte of a directory's name can end the sequence or start another. It is
// "" for a path that is not absolute.
func cwdURL(host, dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/x
	}
	// A hostname is letters, digits, dots and hyphens; anything else in it
	// is dropped rather than sent to the terminal.
	host = strings.Map(func(r rune) rune {
		if r == '-' || r == '.' || r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, host)
	// Some terminals split an OSC on ";", which a URL may carry bare.
	return "file://" + host + strings.ReplaceAll((&url.URL{Path: p}).EscapedPath(), ";", "%3B")
}
