package tui

import (
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/tool"
)

func TestCwdURLIsPercentEncoded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	got := cwdURL("my-box.lan\x07", "/home/u/a b;c%d\x1b]é")
	want := "file://my-box.lan/home/u/a%20b%3Bc%25d%1B%5D%C3%A9"
	if got != want {
		t.Errorf("cwdURL = %q, want %q", got, want)
	}
	if got := cwdURL("h", "rel"); got != "" {
		t.Errorf("relative path sent as %q", got)
	}
}

func TestCwdIsReportedLocallyOnly(t *testing.T) {
	h := newHarness(t)
	var out strings.Builder
	h.m.term.out = &out

	h.m.reportCwd()
	if !strings.HasPrefix(out.String(), "\x1b]7;file://") || !strings.HasSuffix(out.String(), "\x07") {
		t.Fatalf("wrote %q", out.String())
	}

	out.Reset()
	ws := tool.NewLocal(h.m.opts.Cwd)
	ws.Set(farHost{})
	h.m.opts.Workspace = ws
	h.m.reportCwd()
	h.m.opts.Workspace, h.m.opts.Plain = nil, true
	h.m.reportCwd()
	if out.Len() != 0 {
		t.Fatalf("wrote %q under /ssh or in plain mode", out.String())
	}
}

func TestCdReportsTheNewDirectory(t *testing.T) {
	m, _, _, sib := cdModel(t)
	var out strings.Builder
	m.term.out = &out
	m.cdCommand("../sibling")
	if host := strings.TrimPrefix(out.String(), "\x1b]7;file://"); host == out.String() || !strings.Contains(host, cwdURL("", sib)[len("file://"):]) {
		t.Fatalf("wrote %q after /cd to %s", out.String(), sib)
	}
}
