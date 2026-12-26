package webui

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

func TestFileRefOffersOpenOnlyInsideTheWorkspace(t *testing.T) {
	work, added, outside := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{work, added, outside} {
		if err := os.WriteFile(filepath.Join(d, "a.go"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws := tool.NewLocal(work)
	if err := ws.AddDir(added); err != nil {
		t.Fatal(err)
	}
	s := &server{dir: work, opts: Options{Workspace: ws}}

	for name, want := range map[string]bool{
		"a.go":                         true,
		filepath.Join(added, "a.go"):   true,
		filepath.Join(outside, "a.go"): false,
		"gone.go":                      false,
	} {
		r := s.fileRef(name, 3)
		if r == nil || r.Open != want || !filepath.IsAbs(r.Path) || r.Line != 3 {
			t.Errorf("fileRef(%q) = %+v, want open %v", name, r, want)
		}
	}
	// A link out of the workspace is not inside it.
	if err := os.Symlink(filepath.Join(outside, "a.go"), filepath.Join(work, "link.go")); err == nil {
		if r := s.fileRef("link.go", 0); r == nil || r.Open {
			t.Errorf("a link leading outside = %+v, want no open", r)
		}
	}
	for _, name := range []string{"", "bad\nname", ".", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefghij-AAAAAAAA"} {
		if r := s.fileRef(name, 0); r != nil {
			t.Errorf("fileRef(%q) = %+v, want nothing", name, r)
		}
	}
}

func TestEditorLinksNeedABrowserOnThisMachine(t *testing.T) {
	s := &server{opts: Options{Workspace: tool.NewLocal(t.TempDir())}}
	for _, c := range []struct {
		remote, host, forwarded string
		want                    bool
	}{
		{"127.0.0.1:50000", "127.0.0.1:8787", "", true},
		{"[::1]:50000", "localhost:8787", "", true},
		{"192.168.1.9:50000", "192.168.1.2:8787", "", false},
		{"192.168.1.9:50000", "localhost:8787", "", false},
		{"127.0.0.1:50000", "box.tailnet.ts.net", "", false},
		{"127.0.0.1:50000", "localhost:8787", "203.0.113.7", false},
	} {
		r := httptest.NewRequest("GET", "/api/workspace", nil)
		r.RemoteAddr, r.Host = c.remote, c.host
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := s.canOpenEditor(r); got != c.want {
			t.Errorf("canOpenEditor(%+v) = %v", c, got)
		}
	}
}

func TestToolFileNamesTheLineWorthOpening(t *testing.T) {
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.go"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{dir: work, opts: Options{Workspace: tool.NewLocal(work)}}
	patch := "--- a/a.go\n+++ b/a.go\n@@ -10,3 +10,4 @@\n one\n two\n+new\n three\n"
	for _, c := range []struct {
		tool, input, preview string
		line                 int
		none                 bool
	}{
		{tool: "edit_file", input: `{"path":"a.go"}`, preview: patch, line: 12},
		{tool: "read_file", input: `{"path":"a.go","offset":40}`, line: 40},
		{tool: "grep", input: `{"path":"a.go"}`, none: true},
		{tool: "api__get", input: `{"path":"a.go"}`, none: true},
		{tool: "bash", input: `{"command":"ls"}`, none: true},
	} {
		r := s.toolFile(c.tool, c.input, c.preview)
		if c.none != (r == nil) || (r != nil && r.Line != c.line) {
			t.Errorf("toolFile(%s %s) = %+v", c.tool, c.input, r)
		}
	}
}

func TestDiffFilesAreNamedFromTheTopOfTheRepository(t *testing.T) {
	top := t.TempDir()
	sub := filepath.Join(top, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(sub, "a.go"), filepath.Join(top, "up.go")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &server{dir: sub, opts: Options{Workspace: tool.NewLocal(sub)}}
	got := s.diffFiles(top, "diff --git a/sub/a.go b/sub/a.go\n--- a/sub/a.go\n+++ b/sub/a.go\n@@ -1 +1 @@\n-x\n+++ b/not-a-header\n"+
		"diff --git a/up.go b/up.go\n--- a/up.go\n+++ b/up.go\n@@ -1 +1 @@\n"+
		"diff --git a/old.go b/old.go\n--- a/old.go\n+++ /dev/null\n@@ -1 +0,0 @@\n")
	if len(got) != 3 || !got["sub/a.go"].Open || got["up.go"].Open || got["old.go"].Open {
		t.Fatalf("diffFiles = %v", got)
	}
}

func TestGuestEntryCarriesNoFile(t *testing.T) {
	e := guestEntry(&entry{ID: "e1", Kind: "tool", File: &fileRef{Path: "/home/owner/a.go"}})
	if e == nil || e.File != nil {
		t.Fatalf("guest entry = %+v", e)
	}
}

func TestChangeStatsFindsTheFirstChangedLine(t *testing.T) {
	c := agent.Change{Before: []byte("a\nb\nc\nd\ne\nf\n"), After: []byte("a\nb\nc\nd\nE\nf\n")}
	if add, del, line := changeStats(c); add != 1 || del != 1 || line != 5 {
		t.Fatalf("changeStats = +%d -%d at %d", add, del, line)
	}
}
