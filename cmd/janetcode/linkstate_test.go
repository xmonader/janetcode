package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/memory"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/trust"
)

// What a project had on record under the link it is reached through
// (trust, memory, prompt history) is found by its real name.
func TestStateRecordedUnderALinkIsKept(t *testing.T) {
	real, link := linkedProject(t)
	cfgDir, dataDir := t.TempDir(), t.TempDir()
	sessDir := filepath.Join(dataDir, "sessions")
	ts := trust.Store{Path: filepath.Join(cfgDir, "mcp-trust.json")}
	for k, v := range map[string]string{trust.ProjectKey(link): "full:h", trust.HooksKey(link): "hooks", link: "mcp", trust.VerifyKey(real): "new", trust.VerifyKey(link): "old"} {
		if err := ts.Trust(k, v); err != nil {
			t.Fatal(err)
		}
	}
	files := func(dir string) []string {
		key := memory.Key(dir)
		hash := filepath.Base(session.ArchiveDir(sessDir, dir))
		return []string{
			filepath.Join(dataDir, "memory", key, "fact.md"), filepath.Join(dataDir, "memory", "inbox-"+key, "note.md"),
			filepath.Join(dataDir, "archive", hash, "out.txt"), filepath.Join(dataDir, "history", hash+".jsonl"),
			filepath.Join(cfgDir, "permissions", key+".json"), filepath.Join(cfgDir, "hints", key+".json"),
		}
	}
	put := func(p, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old, now := files(link), files(real)
	for _, p := range old {
		put(p, "old")
	}
	put(now[3], "new") // already in use under the real name: left alone

	adoptLinkState(link, real, cfgDir, sessDir)

	for i, p := range now {
		want := "old"
		if i == 3 {
			want = "new"
		}
		if b, err := os.ReadFile(p); string(b) != want {
			t.Errorf("%s = %q, %v; want %q", p, b, err, want)
		}
	}
	if lvl, _ := ts.RecordedLevel(real); lvl != trust.Full {
		t.Errorf("trust = %v", lvl)
	}
	if !ts.Trusted(trust.HooksKey(real), "hooks") || !ts.Trusted(real, "mcp") || !ts.Trusted(trust.VerifyKey(real), "new") {
		t.Error("an approval was lost or replaced")
	}
}
