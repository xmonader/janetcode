package agent

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
)

// Outline reads (config outline_reads): the model's own whole-file
// read_file of a long source file is answered with an outline (see
// internal/tool/outline.go). A file the user named with @path or attached
// is read in full, as the user put it in the conversation on purpose.

// SetOutlineReads turns outline reads on or off (/config outline_reads).
func (a *Agent) SetOutlineReads(on bool) {
	a.featMu.Lock()
	a.OutlineReads = on
	a.featMu.Unlock()
}

// OutlineReadsOn is OutlineReads, safe to read while a turn runs.
func (a *Agent) OutlineReadsOn() bool {
	a.featMu.Lock()
	defer a.featMu.Unlock()
	return a.OutlineReads
}

// userNamed reports whether the user named the file a read_file call asks
// for: an @path whose content is attached to one of their messages, or a
// read-only attachment (/attach).
func (a *Agent) userNamed(input json.RawMessage) bool {
	path := inputPath(input)
	if path == "" {
		return false
	}
	abs := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.RootDir(), p)
		}
		return filepath.Clean(p)
	}
	want := abs(path)
	_, attached := a.Workspace.Admission().Lines()
	for _, p := range attached {
		if abs(p) == want {
			return true
		}
	}
	for _, m := range a.Messages {
		if m.Role != llm.RoleUser {
			continue
		}
		for _, b := range m.Blocks {
			if b.Type != llm.BlockText {
				continue
			}
			// The blocks prompt.ExpandMentions writes.
			for _, rest := range strings.Split(b.Text, "<attached path=")[1:] {
				var p string
				if _, err := fmt.Sscanf(rest, "%q", &p); err == nil && abs(p) == want {
					return true
				}
			}
		}
	}
	return false
}
