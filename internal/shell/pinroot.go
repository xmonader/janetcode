package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

var pinned sync.Map // a write root as granted -> the directory it was then

// PinRoot is the directory a write root led to when it was first granted
// or used. A root may be a link, and one in a writable place can be
// pointed elsewhere by a sandboxed command: resolved anew for the next
// command, it would open whatever the first one chose.
func PinRoot(dir string) string {
	dir = filepath.Clean(dir)
	if real, ok := pinned.Load(dir); ok {
		return real.(string)
	}
	real, _ := pinned.LoadOrStore(dir, realName(dir))
	return real.(string)
}

// GrantRoot pins a root to the directory it leads to now, whatever it was
// before: for a root the person names themselves.
func GrantRoot(dir string) {
	dir = filepath.Clean(dir)
	pinned.Store(dir, realName(dir))
}

// RestoreRoot pins a root to the directory it was in an earlier process.
func RestoreRoot(dir, real string) { pinned.Store(filepath.Clean(dir), filepath.Clean(real)) }

// realName is dir with the links on its way resolved, as far as it
// exists: a directory still to be made is named by where it would be.
func realName(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(realName(parent), filepath.Base(dir))
}

// heldRoot is the directory a root is pinned to, checked for use now: the
// pin is a path, and a command that may write above it can put a link
// there. exists is false when nothing is there to grant.
func heldRoot(dir string) (real string, exists bool, err error) {
	real = PinRoot(dir)
	now, err := filepath.EvalSymlinks(real)
	switch {
	case os.IsNotExist(err):
		return real, false, nil
	case err != nil:
		return real, false, fmt.Errorf("sandbox: write root %s: %w", dir, err)
	case now != real:
		return real, false, fmt.Errorf("sandbox: the write root %s was granted as %s, which now leads to %s; put the directory back, or grant the root again (/add-dir, or a restart)", dir, real, now)
	}
	return real, true, nil
}

// heldRoots are the directories of the roots that exist.
func heldRoots(roots []string) ([]string, error) {
	var out []string
	for _, r := range roots {
		real, exists, err := heldRoot(r)
		if err != nil {
			return nil, err
		}
		if exists {
			out = append(out, real)
		}
	}
	return out, nil
}
