package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/gitx/gitxtest"
)

// dvDrive delivers msg and runs the viewer's git commands to their end,
// as the program would.
func dvDrive(h *harness, msg tea.Msg) {
	mm, cmd := h.m.Update(msg)
	h.m = mm.(*model)
	dvRun(h, cmd)
}

func dvRun(h *harness, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch out := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range out {
			dvRun(h, c)
		}
	case diffViewMsg:
		dvDrive(h, out)
	}
}

func dvType(h *harness, s string) {
	for _, r := range s {
		dvDrive(h, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func dvFrame(h *harness) string { return plain(h.m.View()) }

func dvWrite(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func dvGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

// numbered is a file of n lines "line i", with the lines in change given
// other text.
func numbered(n int, change map[int]string) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		if s, ok := change[i]; ok {
			sb.WriteString(s + "\n")
			continue
		}
		sb.WriteString("line i" + strconv.Itoa(i) + "\n")
	}
	return sb.String()
}

func dvRepoHarness(t *testing.T, files map[string]string, responses ...string) *harness {
	t.Helper()
	h := newHarness(t)
	for _, r := range responses {
		p := h.m.opts.Agent.Provider.(*scripted)
		p.responses = append(p.responses, said(r))
	}
	root := h.m.opts.Cwd
	gitxtest.InitRepo(t, root)
	for name, body := range files {
		dvWrite(t, root, name, body)
	}
	dvGit(t, root, "add", "-A")
	dvGit(t, root, "commit", "-qm", "c", "--allow-empty")
	return h
}

func dvOpen(h *harness, line string) {
	h.keys(line)
	dvDrive(h, tea.KeyMsg{Type: tea.KeyEnter})
}

func dvFits(t *testing.T, h *harness) {
	t.Helper()
	lines := strings.Split(h.m.View(), "\n")
	if len(lines) != h.m.height {
		t.Errorf("frame is %d rows in a window of %d:\n%s", len(lines), h.m.height, dvFrame(h))
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w > h.m.width {
			t.Errorf("row is %d columns in a window of %d: %q", w, h.m.width, plain(l))
		}
	}
}

func TestDiffViewShowsAndMoves(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{
		"a.txt":   numbered(40, nil),
		"gone.go": "package gone\n",
		"old.go":  "package old\n\nfunc F() {}\n",
		"bin.dat": "a\x00b",
	})
	root := h.m.opts.Cwd
	dvWrite(t, root, "a.txt", numbered(40, map[int]string{3: "\tfirst change 世界", 30: "second change \xff\x1b[31m"}))
	dvWrite(t, root, "bin.dat", "a\x00c")
	if err := os.Remove(filepath.Join(root, "gone.go")); err != nil {
		t.Fatal(err)
	}
	dvGit(t, root, "mv", "old.go", "new.go")
	dvWrite(t, root, "extra.txt", "brand new\n")

	dvOpen(h, "/diff view")
	if h.m.mode() != modeDiff {
		t.Fatalf("not open:\n%s", dvFrame(h))
	}
	v := dvFrame(h)
	for _, want := range []string{"diff vs HEAD", "a.txt", "gone.go", "new.go", "extra.txt", "bin.dat",
		"hunk 1/2", "first change 世界"} {
		if !strings.Contains(v, want) {
			t.Errorf("first frame lacks %q:\n%s", want, v)
		}
	}
	dvFits(t, h)

	dvType(h, "]")
	if v = dvFrame(h); !strings.Contains(v, "second change �") || strings.Contains(h.m.View(), "\x1b[31msecond") {
		t.Errorf("] did not reach the second hunk:\n%s", v)
	}
	seen := map[string]string{}
	for range 4 {
		dvType(h, "n")
		f, _ := h.m.dv.view.current()
		seen[f.path] = dvFrame(h)
		dvFits(t, h)
	}
	for path, want := range map[string]string{
		"bin.dat": "binary file", "gone.go": "package gone",
		"new.go": "renamed from old.go", "extra.txt": "brand new",
	} {
		if !strings.Contains(seen[path], want) {
			t.Errorf("%s lacks %q:\n%s", path, want, seen[path])
		}
	}
	dvType(h, "?")
	if v = dvFrame(h); !strings.Contains(v, "next and previous hunk") {
		t.Errorf("no help:\n%s", v)
	}
	dvType(h, "qq")
	if h.m.mode() != modePrompt {
		t.Fatalf("q did not close: %s", h.m.mode())
	}
}

func TestDiffViewNarrowSplitAndResize(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": numbered(9, nil), "b.txt": "b\n"})
	dvWrite(t, h.m.opts.Cwd, "a.txt", numbered(9, map[int]string{5: "changed five " + strings.Repeat("長", 200)}))
	dvWrite(t, h.m.opts.Cwd, "b.txt", "c\n")
	dvOpen(h, "/diff view")

	dvDrive(h, tea.WindowSizeMsg{Width: 60, Height: 12})
	if v := dvFrame(h); strings.Contains(v, "b.txt") {
		t.Errorf("the list shows on a narrow window:\n%s", v)
	}
	dvFits(t, h)
	dvType(h, "f")
	if v := dvFrame(h); !strings.Contains(v, "b.txt") {
		t.Errorf("f did not show the list:\n%s", v)
	}
	dvFits(t, h)
	dvType(h, "v")
	if h.m.dvSplit() {
		t.Error("split on a narrow pane")
	}
	dvDrive(h, tea.WindowSizeMsg{Width: 160, Height: 20})
	v := dvFrame(h)
	if !h.m.dvSplit() {
		t.Fatal("no split on a wide window")
	}
	paired := false
	for _, l := range strings.Split(v, "\n") {
		paired = paired || strings.Contains(l, "-line i5") && strings.Contains(l, "+changed five")
	}
	if !paired {
		t.Errorf("old and new line are not side by side:\n%s", v)
	}
	dvFits(t, h)
	for _, w := range []int{1, 9, 30} {
		dvDrive(h, tea.WindowSizeMsg{Width: w, Height: 3})
		h.m.View()
	}
}

func TestDiffViewReviewedMarks(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	root := h.m.opts.Cwd
	dvWrite(t, root, "a.txt", "a2\n")
	dvWrite(t, root, "b.txt", "b2\n")
	dvOpen(h, "/diff view")
	dvType(h, "mnm")
	dvType(h, "q")
	dvWrite(t, root, "b.txt", "b3\n")
	dvOpen(h, "/diff view")
	if v := dvFrame(h); !strings.Contains(v, "✓M a.txt") || strings.Contains(v, "✓M b.txt") {
		t.Errorf("a.txt keeps its mark, b.txt changed and loses it:\n%s", v)
	}
}

func TestDiffViewMouse(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": numbered(80, nil), "b.txt": "b\n"})
	dvWrite(t, h.m.opts.Cwd, "a.txt", strings.ReplaceAll(numbered(80, nil), "line", "LINE"))
	dvWrite(t, h.m.opts.Cwd, "b.txt", "c\n")
	dvOpen(h, "/diff view")
	dvFrame(h)
	dvDrive(h, tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, X: 60, Y: 5})
	if h.m.dv.view.off != 3 {
		t.Errorf("wheel: off = %d", h.m.dv.view.off)
	}
	dvDrive(h, tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 60, Y: 5})
	if h.m.dv.view.cur != 7 {
		t.Errorf("click: cur = %d", h.m.dv.view.cur)
	}
	dvDrive(h, tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 3, Y: 2})
	if f, _ := h.m.dv.view.current(); f.path != "b.txt" {
		t.Errorf("click on the list chose %q", f.path)
	}
}

func TestDiffViewEmptyHugeSecretAndNoCommit(t *testing.T) {
	h := dvRepoHarness(t, nil)
	dvOpen(h, "/diff view")
	if v := dvFrame(h); !strings.Contains(v, "working tree is clean") {
		t.Errorf("empty diff:\n%s", v)
	}
	dvType(h, "jn]mv")
	root := h.m.opts.Cwd
	dvWrite(t, root, "huge.txt", strings.Repeat("x\n", dvMaxBytes))
	dvWrite(t, root, "key.env", "API_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789\n-----BEGIN RSA PRIVATE KEY-----\nMIIkeybody\n-----END RSA PRIVATE KEY-----\n")
	dvType(h, "r")
	if v := dvFrame(h); !strings.Contains(v, "too large to show whole") {
		t.Errorf("huge file:\n%s", v)
	}
	dvType(h, "n")
	if v := dvFrame(h); strings.Contains(v, "ghp_abc") || strings.Contains(v, "MIIkeybody") {
		t.Errorf("secret on screen:\n%s", v)
	}

	bare := newHarness(t)
	gitxtest.InitRepo(t, bare.m.opts.Cwd)
	dvWrite(t, bare.m.opts.Cwd, "s.txt", "staged\n")
	dvGit(t, bare.m.opts.Cwd, "add", "s.txt")
	dvOpen(bare, "/diff view")
	if v := dvFrame(bare); !strings.Contains(v, "+staged") {
		t.Errorf("no commit yet:\n%s", v)
	}
}

func TestDiffViewOutsideARepository(t *testing.T) {
	h := newHarness(t)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(h.m.opts.Cwd))
	dvOpen(h, "/diff view")
	if v := dvFrame(h); h.m.mode() != modePrompt || !strings.Contains(v, "needs a git repository") {
		t.Errorf("no refusal:\n%s", v)
	}
}

// A prompt takes the screen from the viewer, and what was being typed at
// the viewer does not answer it.
func TestDiffViewYieldsToAPermissionPrompt(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": "a\n"})
	dvOpen(h, "/diff view")
	dvType(h, "j")
	reply := make(chan verdict, 1)
	dvDrive(h, permissionMsg{ctx: context.Background(), call: agent.ToolCall{ID: "c", Name: "bash"}, reply: reply})
	if h.m.dv.view != nil || h.m.mode() != modeApprove {
		t.Fatalf("the viewer is still up: %s\n%s", h.m.mode(), dvFrame(h))
	}
	if v := dvFrame(h); !strings.Contains(v, "approval needed") {
		t.Errorf("the prompt is not on screen:\n%s", v)
	}
	dvType(h, "nyac")
	h.enter()
	if h.m.pending == nil || h.m.denying || len(reply) != 0 {
		t.Fatal("keys meant for the viewer answered the prompt")
	}
}

// c writes through the /diff comment backend, the comment shows under its
// line, and s starts one turn with it.
func TestDiffViewCommentsAndSends(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"sub dir/a.go": "package a\n\nvar x = 1\n\nvar y = 1\n"}, "addressed")
	dvWrite(t, h.m.opts.Cwd, "sub dir/a.go", "package a\n\nvar x = 2\n\nvar y = 1\n")
	dvOpen(h, "/diff view")
	dvFrame(h)
	dvType(h, "s")
	if v := dvFrame(h); !strings.Contains(v, "no comments to send") {
		t.Errorf("s with nothing:\n%s", v)
	}
	// The cursor starts on the removed line: it names the line after it.
	dvType(h, "c")
	dvType(h, "why two? q")
	dvDrive(h, tea.KeyMsg{Type: tea.KeyEnter})
	got := h.m.opts.Agent.DiffComments()
	if len(got) != 1 || got[0].Path != "sub dir/a.go" || got[0].From != 3 || got[0].Text != "why two? q" ||
		!strings.Contains(got[0].Quote, "+var x = 2") || !strings.Contains(got[0].Quote, "-var x = 1") {
		t.Fatalf("comments = %+v\n%s", got, dvFrame(h))
	}
	lines := strings.Split(dvFrame(h), "\n")
	for i, l := range lines {
		if strings.Contains(l, "● why two? q") && !strings.Contains(lines[i-1], "+var x = 2") {
			t.Errorf("the comment is not under its line:\n%s", dvFrame(h))
		}
	}
	if !strings.Contains(dvFrame(h), "● why two? q") {
		t.Fatalf("no comment inline:\n%s", dvFrame(h))
	}
	dvDrive(h, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if h.m.dv.view != nil || !h.m.turn.running {
		t.Fatalf("s did not close and send:\n%s", dvFrame(h))
	}
	h.pump(func() bool { return !h.m.turn.running })
	if len(h.m.opts.Agent.DiffComments()) != 0 {
		t.Error("comments kept after send")
	}
}

func TestDiffViewRevertsTheHunkUnderTheCursor(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": numbered(40, nil)})
	root := h.m.opts.Cwd
	dvWrite(t, root, "a.txt", numbered(40, map[int]string{3: "three", 30: "thirty"}))
	dvOpen(h, "/diff view")
	dvFrame(h)
	read := func() string {
		data, err := os.ReadFile(filepath.Join(root, "a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	dvType(h, "]x")
	if v := dvFrame(h); !strings.Contains(v, "revert hunk 2 of a.txt?") {
		t.Fatalf("no confirmation:\n%s", v)
	}
	dvType(h, "n")
	if !strings.Contains(read(), "thirty") {
		t.Fatal("reverted without y")
	}
	dvType(h, "xy")
	if got := read(); got != numbered(40, map[int]string{3: "three"}) {
		t.Fatalf("after the revert:\n%s\n%s", got, dvFrame(h))
	}
	if v := dvFrame(h); strings.Contains(v, "thirty") || !strings.Contains(v, "hunk 1/1") {
		t.Errorf("the view was not read again:\n%s", v)
	}

	// A hunk that is staged is not one /diff revert undoes.
	dvGit(t, root, "add", "a.txt")
	dvType(h, "rxy")
	if v := dvFrame(h); !strings.Contains(v, "not among the unstaged") && !strings.Contains(v, "no tracked changes") {
		t.Errorf("staged hunk:\n%s", v)
	}
	if !strings.Contains(read(), "three") {
		t.Fatal("a staged hunk was reverted")
	}
}

func TestDiffViewRefusesToCommentOnAChangedDiff(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": "a\n"})
	dvWrite(t, h.m.opts.Cwd, "a.txt", "b\n")
	dvOpen(h, "/diff view")
	dvFrame(h)
	dvType(h, "cwords")
	dvWrite(t, h.m.opts.Cwd, "a.txt", "c\n")
	dvDrive(h, tea.KeyMsg{Type: tea.KeyEnter})
	if v := dvFrame(h); len(h.m.opts.Agent.DiffComments()) != 0 || !strings.Contains(v, "changed since it was read") {
		t.Errorf("accepted:\n%s", v)
	}
}

// /diff view <base> shows what the branch added since it left the base,
// commits and uncommitted work, and takes no comment or revert.
func TestDiffViewAgainstABase(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": "a\n"})
	root := h.m.opts.Cwd
	dvGit(t, root, "branch", "trunk")
	dvGit(t, root, "checkout", "-qb", "topic")
	dvWrite(t, root, "committed.txt", "on the branch\n")
	dvGit(t, root, "add", "-A")
	dvGit(t, root, "commit", "-qm", "topic")
	dvGit(t, root, "checkout", "-q", "trunk")
	dvWrite(t, root, "trunk-only.txt", "later\n")
	dvGit(t, root, "add", "-A")
	dvGit(t, root, "commit", "-qm", "moved on")
	dvGit(t, root, "checkout", "-q", "topic")
	dvWrite(t, root, "a.txt", "uncommitted\n")

	dvOpen(h, "/diff view trunk")
	v := dvFrame(h)
	for _, want := range []string{"merge base with trunk", "read-only", "a.txt", "committed.txt"} {
		if !strings.Contains(v, want) {
			t.Errorf("lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "trunk-only") {
		t.Errorf("compared with the tip, not the merge base:\n%s", v)
	}
	dvType(h, "x")
	if v = dvFrame(h); h.m.dv.view.confirm != nil || !strings.Contains(v, "read-only against trunk") {
		t.Errorf("x offered:\n%s", v)
	}
	dvType(h, "c")
	if h.m.dv.view.writing != nil {
		t.Error("c offered")
	}
	dvType(h, "q")

	for _, bad := range []string{"--output=owned", "-p", "nosuch", "HEAD:a.txt"} {
		dvOpen(h, "/diff view "+bad)
		if h.m.mode() != modePrompt {
			t.Errorf("%q opened the viewer:\n%s", bad, dvFrame(h))
		}
	}
	if _, err := os.Stat(filepath.Join(root, "owned")); err == nil {
		t.Error("the ref was read as an option")
	}
}

// v keeps the cursor on its line, a removed one included.
func TestDiffViewSplitKeepsTheLine(t *testing.T) {
	h := dvRepoHarness(t, map[string]string{"a.txt": numbered(9, nil)})
	dvWrite(t, h.m.opts.Cwd, "a.txt", strings.ReplaceAll(numbered(9, nil), "line i5\n", ""))
	dvOpen(h, "/diff view")
	dvDrive(h, tea.WindowSizeMsg{Width: 160, Height: 20})
	dvFrame(h)
	v := h.m.dv.view
	was := v.cur
	for range 2 {
		dvType(h, "v")
		if v.cur != was {
			t.Fatalf("cursor moved from row %d to %d:\n%s", was, v.cur, dvFrame(h))
		}
	}
}
