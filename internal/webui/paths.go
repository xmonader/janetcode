package webui

import (
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/xmonader/janetcode/internal/secret"
)

// This file is what the page needs to copy a file's path or open it in the
// user's editor. The server works out the path, so the page never builds
// one from text a model or a repository wrote, and it says when opening
// can work at all. None of it reaches a guest (guestEntry copies a fixed
// list of fields, and /api/ takes only the owner's token).

// fileRef is a file the page may offer to copy or open.
type fileRef struct {
	// Path is absolute, on whichever machine the workspace is.
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	// Open is set for a regular file on this machine that lies inside the
	// session's directory or an added one.
	Open bool `json:"open,omitempty"`
	// Download is set for one the page may also fetch (download.go).
	Download bool `json:"download,omitempty"`
}

// remoteRoot is the workspace's directory when /ssh or /docker moved it
// off this machine, and whether it did.
func (s *server) remoteRoot() (string, bool) {
	ws := s.opts.Workspace
	if ws.Local() {
		return "", false
	}
	return ws.Root(), true
}

// fileRef resolves name, as a tool was given it, to a reference; nil when
// it is no file path worth offering.
func (s *server) fileRef(name string, line int) *fileRef {
	if root, remote := s.remoteRoot(); remote {
		if !usablePath(name) {
			return nil
		}
		if !path.IsAbs(name) {
			name = path.Join(root, name)
		}
		return &fileRef{Path: name, Line: line}
	}
	return s.localRef(s.cwd(), name, line)
}

// localRef is fileRef for a file on this machine, named relative to base.
func (s *server) localRef(base, name string, line int) *fileRef {
	if !usablePath(name) {
		return nil
	}
	abs := filepath.FromSlash(name)
	if !filepath.IsAbs(abs) {
		if base == "" {
			return nil
		}
		abs = filepath.Join(base, abs)
	}
	abs = filepath.Clean(abs)
	r := &fileRef{Path: abs, Line: line}
	st, err := os.Stat(abs)
	switch {
	case err != nil:
		return r // gone: its path can still be copied
	case st.IsDir():
		return nil
	}
	if _, remote := s.remoteRoot(); !remote && st.Mode().IsRegular() {
		r.Open = s.inWorkspace(abs)
		if r.Open {
			_, _, err := s.downloadable(abs)
			r.Download = err == nil
		}
	}
	return r
}

// usablePath refuses what could not be a file's name, or should not leave
// the server: control characters and anything that reads as a credential.
func usablePath(p string) bool {
	if p == "" || len(p) > 4096 || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	_, secrets := secret.Redact(p)
	return secrets == 0
}

// inWorkspace reports whether the existing file abs, links followed, lies
// under the session's directory or an added one.
func (s *server) inWorkspace(abs string) bool {
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false
	}
	for _, root := range append([]string{s.cwd()}, s.opts.Workspace.ExtraReal()...) {
		if root == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil {
			if rel, err := filepath.Rel(r, real); err == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}

// canOpenEditor reports whether a link to an editor can work for whoever
// sent r: a browser on this machine, not one behind a proxy, looking at a
// workspace on this machine.
func (s *server) canOpenEditor(r *http.Request) bool {
	if _, remote := s.remoteRoot(); remote {
		return false
	}
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	return loopbackAddr(r.RemoteAddr) && loopbackHost(r.Host)
}

// toolFile is the file a tool call named, at the line worth opening: the
// first one the preview adds, else the line it was asked to read from.
func (s *server) toolFile(tool, input, preview string) *fileRef {
	switch tool {
	case "list_dir", "glob", "grep":
		return nil // their path is where to look, not a file
	}
	if strings.Contains(tool, "__") {
		return nil // an MCP server's "path" may be anything
	}
	var in struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Line   int    `json:"line"`
	}
	if json.Unmarshal([]byte(input), &in) != nil {
		return nil
	}
	line := firstChangedLine(preview)
	if line == 0 {
		line = max(in.Offset, in.Line, 0)
	}
	return s.fileRef(in.Path, line)
}

// firstChangedLine is the new side's number of the first line a unified
// diff adds or removes, 0 when it has no hunk.
func firstChangedLine(patch string) int {
	n, in := 0, false
	for l := range strings.SplitSeq(patch, "\n") {
		if start, ok := hunkStart(l); ok {
			n, in = start, true
			continue
		}
		switch {
		case !in || l == "":
		case l[0] == '+' || l[0] == '-':
			return max(n, 1)
		case l[0] == ' ':
			n++
		}
	}
	return 0
}

// hunkStart reads the new side's first line number off an @@ header.
func hunkStart(l string) (int, bool) {
	if !strings.HasPrefix(l, "@@ ") {
		return 0, false
	}
	_, rest, ok := strings.Cut(l, " +")
	if !ok {
		return 0, false
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// diffFiles is a reference for each file a git patch names, keyed by the
// name the patch uses (from the repository's top).
func (s *server) diffFiles(top, patch string) map[string]*fileRef {
	if _, remote := s.remoteRoot(); remote {
		return nil
	}
	out := map[string]*fileRef{}
	old, header := "", false
	for l := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			old, header = "", true
		case !header:
		case strings.HasPrefix(l, "@@"):
			header = false
		case strings.HasPrefix(l, "--- a/"):
			old = strings.TrimSuffix(l[6:], "\t")
		case strings.HasPrefix(l, "+++ "):
			name := old // a deleted file is +++ /dev/null
			if rest, ok := strings.CutPrefix(l, "+++ b/"); ok {
				name = strings.TrimSuffix(rest, "\t")
			}
			if r := s.localRef(top, name, 0); r != nil {
				out[name] = r
			}
		}
	}
	return out
}
