package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndSave(t *testing.T) {
	cfg, project := t.TempDir(), t.TempDir()
	put := func(dir, name, body string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(cfg, "teams"), "pair.md", "## mine\nx")
	put(filepath.Join(cfg, "teams"), "bad.md", "## a\nnope: 1")
	put(filepath.Join(project, ".janetcode", "teams"), "pair.md", "## theirs\nx")

	got := Load("", cfg)
	if len(got) != 2 || got[0].Err == nil || got[1].Spec.Members[0].Name != "mine" {
		t.Fatalf("untrusted project: %+v", got)
	}
	got = Load(project, cfg)
	if len(got) != 2 || got[1].Source != "project" || got[1].Spec.Members[0].Name != "theirs" {
		t.Fatalf("trusted project: %+v", got)
	}

	spec, err := Parse("adhoc", "## a\nx")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../x", "a/b", "", "."} {
		if _, err := Save(cfg, name, spec, true); err == nil {
			t.Errorf("saved as %q", name)
		}
	}
	if _, err := Save(cfg, "pair", spec, false); err == nil || !strings.Contains(err.Error(), "force") {
		t.Errorf("wrote over a file: %v", err)
	}
	// A link is replaced, not written through.
	outside := filepath.Join(project, "outside")
	put(project, "outside", "keep")
	if err := os.Symlink(outside, filepath.Join(cfg, "teams", "link.md")); err != nil {
		t.Skip("no symlinks here")
	}
	if _, err := Save(cfg, "link", spec, false); err == nil {
		t.Error("wrote over a link without force")
	}
	path, err := Save(cfg, "link", spec, true)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Errorf("wrote through the link: %q", data)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "## a") {
		t.Errorf("saved %q", data)
	}
}
