package webui

import (
	"strings"
	"testing"
)

// Under /s/<n>/ a request with no prefix would reach the front session
// instead of the one on screen: a stream, a socket or a frame has to be
// built with it, and base.js has to run before anything that fetches.
func TestPagePathsFollowTheSessionPrefix(t *testing.T) {
	read := func(name string) string {
		b, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	index := read("index.html")
	if i := strings.Index(index, "<script src="); !strings.HasPrefix(index[i:], `<script src="/static/base.js">`) {
		t.Error("base.js is not the first script of the page")
	}
	for name, want := range map[string]string{
		"control.js":  `eventsURL: JanetPath(`,
		"terminal.js": `JanetPath("/api/term")`,
		"pages.js":    `JanetPath("/page/")`,
	} {
		if !strings.Contains(read(name), want) {
			t.Errorf("%s does not build its URL with the session prefix (%s)", name, want)
		}
	}
}
