package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/skill"
)

func TestSkillsOffIsSavedAndShown(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.m.opts.Cwd, ".janetcode", "skills")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.md"), []byte("steps"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.m.opts.Skills = &skill.Injector{}
	h.m.opts.ConfigPath = filepath.Join(t.TempDir(), "config.json")

	h.typed("/skills off release")
	h.enter()
	data, err := os.ReadFile(h.m.opts.ConfigPath)
	if err != nil || !strings.Contains(string(data), `"disabled_skills"`) || !strings.Contains(string(data), "release") {
		t.Fatalf("config = %s, %v\n%s", data, err, plain(h.m.View()))
	}
	h.typed("/skills")
	h.enter()
	if view := plain(h.m.View()); !strings.Contains(view, " off ") {
		t.Errorf("/skills does not show it off:\n%s", view)
	}
}
