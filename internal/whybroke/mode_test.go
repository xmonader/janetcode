package whybroke

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/xmonader/janetcode/internal/change"
)

// A deleted script comes back executable, before the deletion and after an
// edit that preceded it.
func TestMaterializeKeepsTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no permission bits")
	}
	cs := []change.Change{
		{Seq: 1, Path: "/r/run.sh", Existed: true, Mode: 0o755, Before: []byte("a"), After: []byte("b")},
		{Seq: 2, Path: "/r/run.sh", Existed: true, Mode: 0o755, Before: []byte("b"), Gone: true},
	}
	for k, want := range []string{"a", "b"} {
		d := t.TempDir()
		if err := materialize("/r", d, cs, k); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(d, "run.sh")
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(p); string(data) != want || st.Mode().Perm() != 0o755 {
			t.Errorf("k=%d: %q mode %o, want %q mode 755", k, data, st.Mode().Perm(), want)
		}
	}
}
