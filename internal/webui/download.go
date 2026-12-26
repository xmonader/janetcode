package webui

import (
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/taint"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// This file hands the owner the bytes of a file in the session's folders:
// the files a turn made (a report, a chart, a spreadsheet) and the Download
// button beside Copy path, for a browser on another machine.
//
// It serves only what is under the working directory or an added one, links
// followed, and never a credential or protected file. The file is opened
// first and then checked, component by component, so a name swapped for a
// link after a check cannot be followed (see openExact). Everything goes out
// as an attachment with nosniff and a sandboxing CSP, so an HTML or SVG file
// never runs in the page's origin. A workspace on /ssh or /docker is not
// served. Guests never reach /api/.

var (
	errNotOffered = errors.New("no such file")
	errProtected  = errors.New("that file looks like credentials or settings, so it is not offered")
	errRemote     = errors.New("downloads are not offered while the workspace is on ssh or docker")
)

// downloadRoots are the folders a download may come from, links resolved.
func (s *server) downloadRoots() []string {
	roots := []string{s.cwd()}
	if ws := s.opts.Workspace; ws != nil {
		roots = append(roots, ws.ExtraReal()...)
	}
	var out []string
	for _, r := range roots {
		if r == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(r); err == nil {
			out = append(out, real)
		}
	}
	return out
}

// downloadable resolves abs to a root and the path under it, and refuses
// what must not leave the server.
func (s *server) downloadable(abs string) (root, rel string, err error) {
	if _, remote := s.remoteRoot(); remote {
		return "", "", errRemote
	}
	if !usablePath(abs) || !filepath.IsAbs(abs) {
		return "", "", errNotOffered
	}
	abs = filepath.Clean(abs)
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", errNotOffered
	}
	for _, r := range s.downloadRoots() {
		rel, err := filepath.Rel(r, real)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		// Both spellings: the name asked for and where it leads.
		if s.private(r, abs) || real != abs && s.private(r, real) {
			return "", "", errProtected
		}
		return r, rel, nil
	}
	return "", "", errNotOffered
}

// private reports whether abs holds, or configures, something that stays on
// the server: a protected path, a credential file, key directories and
// janetcode's own settings.
func (s *server) private(root, abs string) bool {
	var protected *perm.Protected
	if ag := s.opts.Agent; ag != nil {
		protected = ag.Protected
	}
	if protected == nil {
		protected = perm.NewProtected(nil)
	}
	if _, ok := protected.MatchPath(abs); ok {
		return true
	}
	if tool.SelfPath(root, abs) != "" {
		return true
	}
	// Lowered: macOS and Windows open .ENV as .env.
	low := strings.ToLower(filepath.ToSlash(abs))
	if taint.SensitivePath(strings.TrimPrefix(low, "/")) == "a credential file" {
		return true
	}
	switch filepath.Ext(low) {
	case ".ppk", ".env", ".kdbx", ".tfstate":
		return true
	}
	return slices.ContainsFunc(strings.Split(low, "/"), func(part string) bool {
		switch part {
		case ".git", ".ssh", ".aws", ".gnupg", ".kube", ".docker":
			return true
		}
		return false
	})
}

// openExact opens the regular file rel under dir without following any
// link: rel is already resolved, so a link met on the way was put there
// after it was checked. Each step is compared with what was opened.
func openExact(dir, rel string) (*os.File, fs.FileInfo, error) {
	at, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, errNotOffered
	}
	defer func() { at.Close() }()
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, p := range parts[:len(parts)-1] {
		was, err := at.Lstat(p)
		if err != nil || !was.IsDir() {
			return nil, nil, errNotOffered
		}
		next, err := at.OpenRoot(p)
		if err != nil {
			return nil, nil, errNotOffered
		}
		at.Close()
		at = next
		if now, err := at.Stat("."); err != nil || !os.SameFile(was, now) {
			return nil, nil, errNotOffered
		}
	}
	name := parts[len(parts)-1]
	was, err := at.Lstat(name)
	if err != nil || !was.Mode().IsRegular() {
		return nil, nil, errNotOffered
	}
	// Non-blocking: a FIFO swapped in here must not hang the request.
	f, err := at.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errNotOffered
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(was, st) {
		f.Close()
		return nil, nil, errNotOffered
	}
	return f, st, nil
}

// imageTypes are the files the page previews in an <img>, which runs no
// script whatever the file says. Every other file is sent as bytes.
var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".bmp": "image/bmp", ".svg": "image/svg+xml",
}

func (s *server) downloadAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	abs := r.URL.Query().Get("path")
	root, rel, err := s.downloadable(abs)
	var f *os.File
	var st fs.FileInfo
	if err == nil {
		f, st, err = openExact(root, rel)
	}
	switch {
	case errors.Is(err, errProtected), errors.Is(err, errRemote):
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	name := filepath.Base(filepath.Clean(abs))
	ctype := imageTypes[strings.ToLower(filepath.Ext(name))]
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if disposition == "" {
		disposition = "attachment"
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", disposition)
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	// Streamed, and no more than the length said: a file still growing is
	// cut there.
	_, _ = io.CopyN(w, f, st.Size())
}

// takeAway are the kinds of file a person would want to take with them;
// source files are left to the changes list.
var takeAway = map[string]bool{}

func init() {
	for _, e := range strings.Fields("pdf doc docx xls xlsx ppt pptx odt ods odp rtf csv tsv txt md markdown html htm ipynb epub " +
		"png jpg jpeg gif webp svg bmp tif tiff zip tar gz tgz bz2 xz 7z mp3 mp4 wav webm") {
		takeAway["."+e] = true
	}
}

// offered reports whether a changed file is worth a row of its own.
func offered(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	if base == "cmakelists.txt" || base == "robots.txt" || strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") {
		return false
	}
	return takeAway[filepath.Ext(base)]
}

const (
	// maxDownloadRows bounds one turn's card; a checkout can change
	// thousands of files.
	maxDownloadRows = 20
	// maxPreview is the largest image the card draws.
	maxPreview = 8 << 20
)

// downloadTurn is the files one turn made or changed.
type downloadTurn struct {
	Turn  int            `json:"turn"`
	Files []downloadFile `json:"files"`
	More  int            `json:"more,omitempty"`
}

type downloadFile struct {
	Path  string `json:"path"` // as the card shows it
	Abs   string `json:"abs"`
	Size  string `json:"size"`
	Stamp int64  `json:"stamp"` // changes when the file does
	Image bool   `json:"image,omitempty"`
}

// downloads lists, per turn, the files worth taking away that the turn made
// or changed: the file tools' changes, and what the turn's checkpoint saw
// change in the tree, which includes what a shell command wrote. A file git
// ignores and no file tool wrote is not seen.
func (s *server) downloads(ag *agent.Agent) []downloadTurn {
	if _, remote := s.remoteRoot(); remote {
		return nil
	}
	byTurn := map[int]map[string]bool{}
	add := func(turn int, path string) {
		if turn <= 0 || !offered(path) {
			return
		}
		if byTurn[turn] == nil {
			byTurn[turn] = map[string]bool{}
		}
		byTurn[turn][path] = true
	}
	for _, c := range ag.Changes() {
		if !c.Undone && !c.Gone {
			add(c.Turn, c.Path)
		}
	}
	for _, cp := range ag.Checkpoints() {
		for _, tf := range cp.Touched {
			if tf.Sum != "" {
				add(cp.Turn, tf.Path)
			}
		}
	}
	turns := make([]int, 0, len(byTurn))
	for t := range byTurn {
		turns = append(turns, t)
	}
	slices.Sort(turns)
	var out []downloadTurn
	for _, t := range turns {
		paths := make([]string, 0, len(byTurn[t]))
		for p := range byTurn[t] {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		row := downloadTurn{Turn: t}
		for _, p := range paths {
			if len(row.Files) == maxDownloadRows {
				row.More++
				continue
			}
			if _, _, err := s.downloadable(p); err != nil {
				continue
			}
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			show := p
			if s.cwd() != "" {
				show = textfmt.RelTo(s.cwd(), p)
			}
			row.Files = append(row.Files, downloadFile{
				Path: show, Abs: p, Size: textfmt.Bytes(st.Size()), Stamp: st.ModTime().UnixNano() / 1e6,
				Image: imageTypes[strings.ToLower(filepath.Ext(p))] != "" && st.Size() <= maxPreview,
			})
		}
		if len(row.Files) > 0 {
			out = append(out, row)
		}
	}
	return out
}
