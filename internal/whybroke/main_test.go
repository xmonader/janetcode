package whybroke

import (
	"fmt"
	"os"
	"testing"

	"github.com/xmonader/janetcode/internal/fsutil"
)

// The temporary directory goes by its real path, as the program's working
// directory does (run in cmd/janetcode resolves it): on macOS it is
// reached through a link, and git names the files in it by the real one.
func TestMain(m *testing.M) {
	if err := os.Setenv("TMPDIR", fsutil.RealDir(os.TempDir())); err != nil {
		fmt.Fprintln(os.Stderr, "whybroke tests:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
