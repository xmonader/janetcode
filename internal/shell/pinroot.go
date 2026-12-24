package shell

import (
	"sync"

	"github.com/xmonader/janetcode/internal/fsutil"
)

var pinned sync.Map // a write root as granted -> the directory it was then

// PinRoot is the directory a write root led to when it was first granted
// or used. A root may be a link, and one in a writable place can be
// pointed elsewhere by a sandboxed command: resolved anew for the next
// command, it would open whatever the first one chose.
func PinRoot(dir string) string {
	real, _ := pinned.LoadOrStore(dir, fsutil.RealDir(dir))
	return real.(string)
}
