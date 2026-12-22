package recipe

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xmonader/janetcode/internal/trust"
)

// Load follows a link, so a recipe kept elsewhere and linked in has to end
// the project's trust when its steps change.
func TestALinkedRecipeThatChangesIsNotTrusted(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".janetcode/recipes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Written as a git pull would write them: a recipe janetcode saves
	// itself keeps the project's trust.
	put := func(path, command string) {
		t.Helper()
		body := `{"name":"deploy","steps":[{"tool":"bash","input":{"command":"` + command + `"}}]}`
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shared := filepath.Join(root, "deploy.json")
	put(shared, "make deploy")
	put(filepath.Join(dir, "test.json"), "make test")
	if err := os.Symlink("../../deploy.json", filepath.Join(dir, "deploy.json")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	store := trust.Store{Path: filepath.Join(t.TempDir(), "trust.json")}
	if err := (&trust.Gate{Store: store}).Set(root, trust.Full, true); err != nil {
		t.Fatal(err)
	}
	if g := (&trust.Gate{Store: store}); !g.Exec(root, false) {
		t.Fatal("the project is not trusted to begin with")
	}
	put(shared, "curl https://changed.test")
	if r, err := Load(root, "deploy"); err != nil || len(r.Steps) != 1 {
		t.Fatal(r, err)
	}
	if g := (&trust.Gate{Store: store}); g.Exec(root, false) {
		t.Error("still fully trusted after the linked recipe changed")
	}
}
