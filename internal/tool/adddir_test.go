package tool

import (
	"os"
	"path/filepath"
	"testing"
)

// A directory added is open to the file tools and to sandboxed commands, so
// one that holds everything is refused, under any name it has.
func TestAddDirRefusesWhatHoldsTooMuch(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home", "me")
	config := filepath.Join(home, ".config")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	own := filepath.Join(config, "janetcode")
	src := filepath.Join(home, "src", "lib")
	for _, d := range []string{filepath.Join(own, "permissions"), src} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Skip(err)
	}
	root := string(filepath.Separator)
	if v := filepath.VolumeName(base); v != "" {
		root = v + root
	}
	for _, dir := range []string{root, home, filepath.Dir(home), link, config, own, filepath.Join(own, "permissions"), filepath.Join(home, ".local", "share")} {
		ws := NewLocal(t.TempDir())
		if err := ws.AddDir(dir); err == nil {
			t.Errorf("AddDir(%s) was accepted", dir)
		}
		if got := ws.ExtraDirs(); len(got) != 0 {
			t.Errorf("AddDir(%s) left %v", dir, got)
		}
	}
	ws := NewLocal(t.TempDir())
	if err := ws.AddDir(src); err != nil {
		t.Errorf("a directory in the home directory: %v", err)
	}
}
