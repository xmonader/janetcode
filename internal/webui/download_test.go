package webui

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

func put(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func downloadServer(t *testing.T) (*server, string, string, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	work, added, outside := t.TempDir(), t.TempDir(), t.TempDir()
	ws := tool.NewLocal(work)
	if err := ws.AddDir(added); err != nil {
		t.Fatal(err)
	}
	s := newServer(context.Background(), Options{Addr: "127.0.0.1:8787", Token: "s3cret", Cwd: work, Workspace: ws})
	return s, work, added, outside
}

func fetch(s *server, path string, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/download?path="+url.QueryEscape(path), nil)
	r.Host = "127.0.0.1:8787"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

func TestDownloadSendsAFileAsAnAttachment(t *testing.T) {
	s, work, added, _ := downloadServer(t)
	name := "rapport é \"x\".html"
	if runtime.GOOS == "windows" { // where a name cannot hold a quote
		name = "rapport é 'x'.html"
	}
	page := put(t, filepath.Join(work, "out", name), "<script>alert(1)</script>")
	w := fetch(s, page, "s3cret")
	if w.Code != 200 || w.Body.String() != "<script>alert(1)</script>" {
		t.Fatalf("code %d body %q", w.Code, w.Body)
	}
	h := w.Header()
	kind, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil || kind != "attachment" || params["filename"] != name {
		t.Errorf("disposition %q (%v)", h.Get("Content-Disposition"), err)
	}
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Content-Length") != "25" {
		t.Errorf("headers %v", h)
	}
	svg := put(t, filepath.Join(added, "a.svg"), "<svg/>")
	w = fetch(s, svg, "s3cret")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("svg in an added dir: %d %v", w.Code, w.Header())
	}
}

func TestDownloadNeedsTheOwnersToken(t *testing.T) {
	s, work, _, _ := downloadServer(t)
	f := put(t, filepath.Join(work, "a.csv"), "1,2")
	for _, token := range []string{"", "wrong"} {
		if w := fetch(s, f, token); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "1,2") {
			t.Errorf("token %q = %d %q", token, w.Code, w.Body)
		}
	}
}

func TestDownloadStaysInsideTheWorkspace(t *testing.T) {
	s, work, _, outside := downloadServer(t)
	secretFile := put(t, filepath.Join(outside, "o.txt"), "outside")
	put(t, filepath.Join(work, "sub", "a.txt"), "a")
	refused := map[string]string{
		"outside":   secretFile,
		"dotdot":    work + "/sub/../../" + filepath.Base(outside) + "/o.txt",
		"relative":  "sub/a.txt",
		"directory": filepath.Join(work, "sub"),
		"root":      work,
		"missing":   filepath.Join(work, "no.txt"),
		"empty":     "",
		"newline":   filepath.Join(work, "a\nb.txt"),
	}
	if os.Symlink(secretFile, filepath.Join(work, "link.txt")) == nil {
		refused["link out"] = filepath.Join(work, "link.txt")
		if err := os.Symlink(outside, filepath.Join(work, "dir")); err != nil {
			t.Fatal(err)
		}
		refused["link dir out"] = filepath.Join(work, "dir", "o.txt")
	}
	for name, p := range refused {
		if w := fetch(s, p, "s3cret"); w.Code == 200 || strings.Contains(w.Body.String(), "outside") {
			t.Errorf("%s: %d %q", name, w.Code, w.Body)
		}
	}
}

func TestDownloadRefusesCredentialsAndProtectedFiles(t *testing.T) {
	s, work, _, _ := downloadServer(t)
	for _, name := range []string{".env", ".env.local", "UPPER.ENV/.ENV", "server.key", "cert.pem", "id_rsa", ".npmrc",
		".git/config", ".ssh/config", ".janetcode/hooks.json", "credentials.json", "k.ppk", "prod.env", "pass.kdbx", "terraform.tfstate"} {
		p := put(t, filepath.Join(work, name), "hush")
		if w := fetch(s, p, "s3cret"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "hush") {
			t.Errorf("%s = %d %q", name, w.Code, w.Body)
		}
	}
	// A harmless name that leads to a credential is the credential.
	if os.Symlink(filepath.Join(work, ".env"), filepath.Join(work, "report.txt")) == nil {
		if w := fetch(s, filepath.Join(work, "report.txt"), "s3cret"); w.Code != http.StatusForbidden {
			t.Errorf("link to .env = %d %q", w.Code, w.Body)
		}
	}
	// The checked-in shape of an .env is not a secret.
	if w := fetch(s, put(t, filepath.Join(work, ".env.example"), "X="), "s3cret"); w.Code != 200 {
		t.Errorf(".env.example = %d", w.Code)
	}
}

// What was checked is what is opened: a link that appears afterwards, on the
// file or a folder above it, is not followed, even to a file inside.
func TestOpenExactFollowsNoLink(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "keys", "secret"), "hush")
	if os.Symlink("keys", filepath.Join(dir, "out")) != nil || os.Symlink("keys/secret", filepath.Join(dir, "report")) != nil {
		t.Skip("no symlinks here")
	}
	for _, rel := range []string{"report", filepath.Join("out", "secret"), "keys"} {
		if f, _, err := openExact(dir, rel); err == nil {
			f.Close()
			t.Errorf("openExact(%q) opened something", rel)
		}
	}
	f, st, err := openExact(dir, filepath.Join("keys", "secret"))
	if err != nil || st.Size() != 4 {
		t.Fatal(err)
	}
	f.Close()
}

func TestDownloadButtonsOnlyWhereTheFileCanBeFetched(t *testing.T) {
	s, work, _, outside := downloadServer(t)
	put(t, filepath.Join(work, "a.go"), "x")
	put(t, filepath.Join(work, ".env"), "x")
	out := put(t, filepath.Join(outside, "a.go"), "x")
	for name, want := range map[string]bool{"a.go": true, ".env": false, out: false, "gone.go": false} {
		if r := s.fileRef(name, 0); r == nil || r.Download != want {
			t.Errorf("fileRef(%q) = %+v, want download %v", name, r, want)
		}
	}
	// Elsewhere than this machine nothing is offered or served.
	s.opts.Workspace.Set(remoteHost{tool.LocalHost(work)})
	if r := s.fileRef("a.go", 0); r == nil || r.Download {
		t.Errorf("remote ref = %+v", r)
	}
	if w := fetch(s, filepath.Join(work, "a.go"), "s3cret"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "ssh") {
		t.Errorf("remote download = %d %q", w.Code, w.Body)
	}
}

type remoteHost struct{ tool.Host }

func (remoteHost) Kind() string { return "ssh" }

// A turn's files worth taking away are listed with what a shell command
// wrote, from the checkpoint; source files and secrets are not.
func TestTurnListsTheFilesWorthTakingAway(t *testing.T) {
	s, work, _, outside := downloadServer(t)
	for _, f := range []string{"report.pdf", "chart.png", "main.go", ".env", "requirements.txt"} {
		put(t, filepath.Join(work, f), "1234")
	}
	var touched []agent.TouchedFile
	for _, f := range []string{"report.pdf", "chart.png", "main.go", ".env", "requirements.txt", "gone.pdf"} {
		touched = append(touched, agent.TouchedFile{Path: filepath.Join(work, f), Sum: "x"})
	}
	touched = append(touched,
		agent.TouchedFile{Path: put(t, filepath.Join(outside, "x.pdf"), "1"), Sum: "x"},
		agent.TouchedFile{Path: put(t, filepath.Join(work, "deleted.pdf"), "1")}) // no sum: the turn removed it
	undo, err := json.Marshal(map[string]any{"checkpoints": []agent.Checkpoint{{Turn: 2, Touched: touched, Manifested: true}}})
	if err != nil {
		t.Fatal(err)
	}
	ag := &agent.Agent{}
	ag.UndoPath = put(t, filepath.Join(t.TempDir(), "undo.json"), string(undo))
	if err := ag.LoadUndo(); err != nil {
		t.Fatal(err)
	}
	got := s.downloads(ag)
	if len(got) != 1 || got[0].Turn != 2 || len(got[0].Files) != 2 {
		t.Fatalf("rows = %+v", got)
	}
	a, b := got[0].Files[0], got[0].Files[1]
	if a.Path != "chart.png" || !a.Image || b.Path != "report.pdf" || b.Image || b.Size == "" {
		t.Fatalf("files = %+v %+v", a, b)
	}
}
