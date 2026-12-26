package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/gitx"
	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

// The web UI takes the same /diff comment commands; its own /diff sheet
// still shows the patch.
func TestWebDiffComments(t *testing.T) {
	s, root := planServer(t)
	gitxtest.InitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"/diff comment new.txt:1 say more", "/diff comments"} {
		if err := s.runCommand(cmd); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.sheetText(t); !strings.Contains(got, "new.txt:1") || !strings.Contains(got, "say more") {
		t.Fatalf("sheet:\n%s", got)
	}
	if n := len(s.opts.Agent.DiffComments()); n != 1 {
		t.Fatalf("%d comments", n)
	}
}

// A click stores a comment on the line that was shown, and nothing when the
// file has moved on since; drop, discard and the status follow.
func TestWebDiffCommentClicks(t *testing.T) {
	s, root := planServer(t)
	gitxtest.InitRepo(t, root)
	file := filepath.Join(root, "new.txt")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("hello\nworld\n")
	h := s.handler()
	post := func(body string, client string) (int, string) {
		r := httptest.NewRequest("POST", "/api/diffcomment", strings.NewReader(body))
		r.Host = "127.0.0.1:8787"
		r.Header.Set(clientHeader, client)
		r.Header.Set("Authorization", "Bearer "+s.opts.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	add := `{"action":"add","path":"new.txt","line":2,"seen":"+world","text":"why"}`
	if code, out := post(add, "owner"); code != http.StatusOK {
		t.Fatal(code, out)
	}
	got := s.statusNow().Drafts
	if len(got) != 1 || got[0].Ref != "new.txt:2" || got[0].Text != "why" {
		t.Fatalf("drafts = %+v", got)
	}
	if code, out := post(add, "intruder"); code != http.StatusConflict || !strings.Contains(out, "conflict") {
		t.Fatal(code, out)
	}
	write("hello\nthere\n")
	if code, out := post(add, "owner"); code != http.StatusConflict || !strings.Contains(out, "changed") {
		t.Fatal(code, out)
	}
	if n := len(s.opts.Agent.DiffComments()); n != 1 {
		t.Fatalf("%d comments after a stale click", n)
	}
	if code, _ := post(`{"action":"drop","n":1,"ref":"new.txt:2","text":"other"}`, "owner"); code != http.StatusConflict {
		t.Fatal("dropped a draft it did not name", code)
	}
	if code, out := post(`{"action":"drop","n":1,"ref":"new.txt:2","text":"why"}`, "owner"); code != http.StatusOK {
		t.Fatal(code, out)
	}
	if n := len(s.statusNow().Drafts); n != 0 {
		t.Fatalf("%d drafts after drop", n)
	}
	// A typed command reaches the same status.
	if err := s.runCommand("/diff comment new.txt:1 typed"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.statusNow().Drafts); n != 1 {
		t.Fatalf("%d drafts after /diff comment", n)
	}
	if code, out := post(`{"action":"discard"}`, "owner"); code != http.StatusOK || len(s.statusNow().Drafts) != 0 {
		t.Fatal(code, out)
	}
}

// The /diff sheet is the diff against HEAD, the one comments are numbered
// by: a staged change is in it.
func TestWebDiffSheetIsAgainstHead(t *testing.T) {
	s, root := planServer(t)
	gitxtest.InitRepo(t, root)
	if _, err := gitx.RunBytes(context.Background(), root, nil, "commit", "-q", "--allow-empty", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitx.RunBytes(context.Background(), root, nil, "add", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := s.runCommand("/diff"); err != nil {
		t.Fatal(err)
	}
	if got := s.sheetText(t); !strings.Contains(got, "+staged") {
		t.Fatalf("sheet:\n%s", got)
	}
}
