package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/trust"
)

func writeProjectFile(t *testing.T, repo, body string) {
	t.Helper()
	dir := filepath.Join(repo, ".janetcode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "worktree.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func trustEnv(t *testing.T) (trust.Store, *trust.Gate) {
	ts := trust.Store{Path: filepath.Join(t.TempDir(), "mcp-trust.json")}
	return ts, &trust.Gate{Store: ts}
}

func TestWorktreeUntrustedCopiesAndRunsNothingThenTrusts(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=frommain\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, repo, `{"copy":[".env"],"setup":["echo setup-ran > setup.marker"]}`)
	ts, gate := trustEnv(t)
	opts := CommandOpts{Store: ts, Gate: gate}

	// Undecided project with no per-file approval: worktree is made, but
	// nothing is copied or run and the output says how to trust it.
	r := CommandWith(ctx, repo, "new feat/untrusted", opts)
	if r.Err != nil || r.Enter == "" {
		t.Fatalf("untrusted new should still make and enter the worktree: %+v", r)
	}
	wt := r.Enter
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Fatalf(".env copied without trust (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "setup.marker")); !os.IsNotExist(err) {
		t.Fatal("setup ran without trust")
	}
	if !strings.Contains(r.Text, "not trusted") || !strings.Contains(r.Text, "/worktree trust") || !strings.Contains(r.Text, "/trust full") {
		t.Fatalf("untrusted text does not say how to trust: %q", r.Text)
	}

	does := "copy `.env`; run at setup `echo setup-ran > setup.marker`"
	if !strings.Contains(r.Text, does) {
		t.Fatalf("untrusted text does not say what would run: %q", r.Text)
	}

	// Per-file trust command enables it for a new worktree.
	if rt := CommandWith(ctx, repo, "trust", opts); rt.Err != nil || !strings.Contains(rt.Text, does) {
		t.Fatalf("trust: %+v", rt)
	}
	r2 := CommandWith(ctx, repo, "new feat/trusted", opts)
	if r2.Err != nil {
		t.Fatalf("trusted new: %v", r2.Err)
	}
	b, err := os.ReadFile(filepath.Join(r2.Enter, ".env"))
	if err != nil || string(b) != "SECRET=frommain\n" {
		t.Fatalf("copied .env = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(r2.Enter, "setup.marker")); err != nil {
		t.Fatal("trusted setup did not run:", err)
	}

	// Editing worktree.json changes its hash, so the approval no longer
	// matches and the new worktree gets nothing.
	writeProjectFile(t, repo, `{"copy":[".env"],"setup":["echo edited > edited.marker"]}`)
	r3 := CommandWith(ctx, repo, "new feat/edited", opts)
	if r3.Err != nil {
		t.Fatalf("after edit new: %v", r3.Err)
	}
	if _, err := os.Stat(filepath.Join(r3.Enter, "edited.marker")); !os.IsNotExist(err) {
		t.Fatal("edited worktree.json ran on an old approval")
	}
	if !strings.Contains(r3.Text, "not trusted") {
		t.Fatalf("edited worktree.json did not say untrusted: %q", r3.Text)
	}

	// A decided non-full project level wins over even a matching per-file
	// approval: approve the edited file directly, set untrusted level, and
	// verify it still does not run. Then full level runs it without a
	// per-file approval.
	mainRoot, _, err := MainCheckout(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	_, hash, _ := LoadProject(mainRoot)
	if err := ts.Trust(trust.WorktreeKey(mainRoot), hash); err != nil {
		t.Fatal(err)
	}
	if err := gate.Set(mainRoot, trust.Untrusted, true); err != nil {
		t.Fatal(err)
	}
	r4 := CommandWith(ctx, repo, "new feat/proj-untrusted", opts)
	if r4.Err != nil || strings.Contains(r4.Text, "setup:") {
		t.Fatalf("project untrusted level let worktree.json run: %+v", r4)
	}
	if _, err := os.Stat(filepath.Join(r4.Enter, "edited.marker")); !os.IsNotExist(err) {
		t.Fatal("project untrusted level copied/ran worktree.json")
	}
	if err := gate.Set(mainRoot, trust.Full, true); err != nil {
		t.Fatal(err)
	}
	ts2 := trust.Store{Path: filepath.Join(t.TempDir(), "empty.json")}
	r5 := CommandWith(ctx, repo, "new feat/proj-full", CommandOpts{Store: ts2, Gate: gate})
	if r5.Err != nil {
		t.Fatal(r5.Err)
	}
	if _, err := os.Stat(filepath.Join(r5.Enter, "edited.marker")); err != nil {
		t.Fatal("full project trust did not run worktree.json without per-file approval:", err)
	}
}

func TestWorktreeSetupCopyRulesModesExcludesAndReuse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes and shell")
	}
	ctx := context.Background()
	repo := initRepo(t)
	// a.txt is tracked with "one\n". Modify it uncommitted in main; the
	// checkout has the committed version and copy must not overwrite it.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("ENV=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(repo, "config"), 0o755)
	os.WriteFile(filepath.Join(repo, "config", "local.dev"), []byte("dev\n"), 0o640)
	os.WriteFile(filepath.Join(repo, "config", "local.prod"), []byte("prod\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "config", "other.txt"), []byte("no\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".env"), []byte("ENV=1\n"), 0o600)
	// A symlink to a file inside the checkout is followed and copied as a
	// regular file (relative links would break under .git).
	if err := os.Symlink(".env", filepath.Join(repo, "link.env")); err != nil {
		t.Fatal(err)
	}

	writeProjectFile(t, repo, `{"copy":[".env",".env","config/local.*","a.txt","link.env"],"setup":["cat .env config/local.dev > combined.txt && rm combined.txt"]}`)
	_, gate := trustEnv(t)
	mainRoot, _, _ := MainCheckout(ctx, repo)
	gate.Set(mainRoot, trust.Full, true)
	opts := CommandOpts{Gate: gate}

	r := CommandWith(ctx, repo, "new feat/copy", opts)
	if r.Err != nil {
		t.Fatalf("new: %v\n%+v", r.Err, r)
	}
	wt := r.Enter
	if b, _ := os.ReadFile(filepath.Join(wt, "a.txt")); string(b) != "one\n" {
		t.Fatalf("existing a.txt was overwritten: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, ".env")); string(b) != "ENV=1\n" {
		t.Fatalf(".env = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "link.env")); string(b) != "ENV=1\n" {
		t.Fatalf("link.env = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "config", "local.dev")); string(b) != "dev\n" {
		t.Fatalf("config/local.dev = %q", b)
	}
	if _, err := os.Stat(filepath.Join(wt, "config", "other.txt")); !os.IsNotExist(err) {
		t.Fatal("non-matching config/other.txt was copied")
	}
	if st, err := os.Stat(filepath.Join(wt, "config", "local.dev")); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("mode of local.dev = %v, want 0640", st)
	}
	if st, err := os.Stat(filepath.Join(wt, ".env")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode of .env = %v, want 0600", st)
	}
	// Copied files are excluded from git: no dirty flag, no ls-files entry,
	// so plain /worktree remove is not blocked by the copied .env.
	if got := gitOut(t, wt, "status", "--porcelain"); got != "" {
		t.Fatalf("git status dirty after copy+setup: %q", got)
	}
	if got := gitOut(t, wt, "ls-files"); strings.Contains(got, ".env") || strings.Contains(got, "local.dev") {
		t.Fatalf("copied files are tracked: %q", got)
	}
	infos, err := List(ctx, repo)
	if err != nil || len(infos) != 1 || infos[0].Dirty {
		t.Fatalf("List Dirty = %+v, %v", infos, err)
	}

	// Reusing the branch must not copy or set up again: delete .env in the
	// worktree and reuse; it stays deleted and the note says reused.
	if err := os.Remove(filepath.Join(wt, ".env")); err != nil {
		t.Fatal(err)
	}
	r2 := CommandWith(ctx, repo, "new feat/copy", opts)
	if r2.Err != nil || r2.Enter != wt || !strings.Contains(r2.Text, "reusing") {
		t.Fatalf("reuse: %+v", r2)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Fatal("reuse copied .env again")
	}
}

func TestWorktreeCopyRejectsTraversalGitAndEscapingSymlinks(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	bad := []string{"../secret", "sub/../../secret", "/etc/passwd", ".git/config", ".git", "sub/.git/HEAD", "", ".", `sub\..\secret`}
	for i, pat := range bad {
		writeProjectFile(t, repo, `{"copy":[`+strconv.Quote(pat)+`]}`)
		if _, _, err := LoadProject(repo); err == nil {
			t.Errorf("case %d: pattern %q accepted", i, pat)
		}
	}
	// Outside symlink target and outside symlinked directory are refused
	// at copy time and the worktree is left in place without the secret.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("OUTSIDE-SECRET"), 0o644)
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(repo, "escape.env")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "escape-dir")); err != nil {
		t.Fatal(err)
	}
	for idx, pat := range []string{"escape.env", "escape-dir/*.txt"} {
		writeProjectFile(t, repo, `{"copy":[`+strconv.Quote(pat)+`],"setup":["echo should-not-run > ran.marker"]}`)
		ts, gate := trustEnv(t)
		mainRoot, _, _ := MainCheckout(ctx, repo)
		gate.Set(mainRoot, trust.Full, true)
		r := CommandWith(ctx, repo, fmt.Sprintf("new feat/symlink-%d", idx), CommandOpts{Store: ts, Gate: gate})
		if r.Err == nil || !strings.Contains(r.Err.Error(), "left in place") || !strings.Contains(r.Err.Error(), "symlink") {
			t.Fatalf("pattern %q: want symlink escape error, got %+v", pat, r)
		}
		// Find the created worktree path in the error text and verify it exists
		// and has no copied outside secret and no setup marker.
		infos, err := List(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		foundLeft := false
		for _, in := range infos {
			if _, err := os.Stat(filepath.Join(in.Path, "escape.env")); err == nil {
				t.Fatalf("outside symlink target copied into %s", in.Path)
			}
			if _, err := os.Stat(filepath.Join(in.Path, "secret.txt")); err == nil {
				t.Fatalf("outside secret copied into %s", in.Path)
			}
			if _, err := os.Stat(filepath.Join(in.Path, "ran.marker")); err == nil {
				t.Fatalf("setup ran after failed copy in %s", in.Path)
			}
			foundLeft = true
		}
		if !foundLeft {
			t.Fatal("worktree was removed after failed copy")
		}
	}
}

func TestWorktreeSetupFailureStopsLeavesWorktreeAndRedacts(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	secretVal := "sk-ant-api03-" + strings.Repeat("A1b2", 8)
	if _, n := secret.Redact("x " + secretVal); n == 0 {
		t.Fatal("test key shape is not redacted by secret.Redact")
	}
	writeProjectFile(t, repo, `{"copy":[],"setup":[
		"printf 'step1\n' > first.marker",
		"printf 'line-one\nlast-boom-line key=SECVAL\n' && exit 7",
		"printf 'step3\n' > third.marker"
	]}`+"\n")
	// Substitute the secret into the failing command's output line.
	data, _ := os.ReadFile(filepath.Join(repo, ProjectFile))
	body := strings.Replace(string(data), "SECVAL", secretVal, 1)
	os.WriteFile(filepath.Join(repo, ProjectFile), []byte(body), 0o644)

	ts, gate := trustEnv(t)
	var progress atomic.Int32
	opts := CommandOpts{Store: ts, Gate: gate, Progress: func(string) { progress.Add(1) }}
	mainRoot, _, _ := MainCheckout(ctx, repo)
	gate.Set(mainRoot, trust.Full, true)

	r := CommandWith(ctx, repo, "new feat/failing-setup", opts)
	if r.Err == nil {
		t.Fatal("failing setup returned no error")
	}
	msg := r.Err.Error()
	for _, want := range []string{"left in place", "exit 7", "last-boom-line", "exit code: 7", "command:"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, secretVal) || strings.Contains(msg, "third.marker") && strings.Contains(msg, "ran third") {
		t.Errorf("error leaked secret or reported wrong failure:\n%s", msg)
	}
	infos, err := List(ctx, repo)
	if err != nil || len(infos) != 1 {
		t.Fatalf("worktree not left registered: %+v %v", infos, err)
	}
	wtPath := infos[0].Path
	if _, err := os.Stat(filepath.Join(wtPath, "first.marker")); err != nil {
		t.Fatal("first setup command did not run")
	}
	if _, err := os.Stat(filepath.Join(wtPath, "third.marker")); !os.IsNotExist(err) {
		t.Fatal("setup continued after first failure")
	}
	if progress.Load() < 2 {
		t.Fatalf("progress calls = %d, want progress shown for setup commands", progress.Load())
	}
}

func TestWorktreeTeardownGatesRemovalUnlessForceOrUntrusted(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	marker := filepath.Join(t.TempDir(), "teardown-ran.txt")
	writeProjectFile(t, repo, `{"teardown":["echo cleaned > `+filepath.ToSlash(marker)+`"]}`)
	ts, gate := trustEnv(t)
	mainRoot, _, _ := MainCheckout(ctx, repo)
	gate.Set(mainRoot, trust.Full, true)
	opts := CommandOpts{Store: ts, Gate: gate}

	// Clean removal runs teardown in the worktree and removes it.
	if r := CommandWith(ctx, repo, "new feat/td-ok", opts); r.Err != nil {
		t.Fatal(r.Err)
	}
	r := CommandWith(ctx, repo, "remove feat/td-ok", opts)
	if r.Err != nil || !strings.Contains(r.Text, "teardown ran") {
		t.Fatalf("remove with teardown: %+v", r)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("teardown did not run")
	}
	os.Remove(marker)

	// Failing teardown stops removal without --force and allows it with.
	writeProjectFile(t, repo, `{"teardown":["echo teardown-last-line; exit 5"]}`)
	if r := CommandWith(ctx, repo, "new feat/td-fail", opts); r.Err != nil {
		t.Fatal(r.Err)
	}
	r = CommandWith(ctx, repo, "remove feat/td-fail", opts)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "teardown-last-line") || !strings.Contains(r.Err.Error(), "removal stopped") {
		t.Fatalf("failing teardown did not stop removal: %+v", r)
	}
	infos, _ := List(ctx, repo)
	if len(infos) != 1 {
		t.Fatalf("worktree was removed after failing teardown: %+v", infos)
	}
	rf := CommandWith(ctx, repo, "remove feat/td-fail --force", opts)
	if rf.Err != nil || !strings.Contains(rf.Text, "--force") {
		t.Fatalf("force remove after failing teardown: %+v", rf)
	}

	// Untrusted file runs no teardown and says how to trust it.
	writeProjectFile(t, repo, `{"teardown":["echo cleaned > `+filepath.ToSlash(marker)+`"]}`)
	if err := gate.Set(mainRoot, trust.Untrusted, true); err != nil {
		t.Fatal(err)
	}
	CommandWith(ctx, repo, "new feat/td-untrusted", opts) // created while untrusted: still fine
	r = CommandWith(ctx, repo, "remove feat/td-untrusted", opts)
	if r.Err != nil {
		t.Fatalf("untrusted remove: %v", r.Err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("untrusted teardown ran")
	}
	if !strings.Contains(r.Text, "teardown skipped") || !strings.Contains(r.Text, "/worktree trust") {
		t.Fatalf("untrusted teardown skip not explained: %q", r.Text)
	}
	_ = ts
}

func TestWorktreeReadsConfigFromMainCheckoutNotBranch(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	// Commit a hostile worktree.json on branch evil, then switch main back
	// to main branch with a good worktree.json on disk.
	gitOut(t, repo, "checkout", "-q", "-b", "evil")
	writeProjectFile(t, repo, `{"setup":["touch BAD_FROM_BRANCH"]}`)
	gitOut(t, repo, "add", ".janetcode/worktree.json")
	gitOut(t, repo, "commit", "-q", "-m", "evil config")
	gitOut(t, repo, "checkout", "-q", "main")
	writeProjectFile(t, repo, `{"setup":["touch GOOD_FROM_MAIN"]}`)

	_, gate := trustEnv(t)
	mainRoot, _, _ := MainCheckout(ctx, repo)
	gate.Set(mainRoot, trust.Full, true)
	r := CommandWith(ctx, repo, "new evil", CommandOpts{Gate: gate}) // branch "evil" already exists: Open checks it out
	if r.Err != nil {
		t.Fatalf("new evil: %v", r.Err)
	}
	if _, err := os.Stat(filepath.Join(r.Enter, "GOOD_FROM_MAIN")); err != nil {
		t.Fatal("main checkout's worktree.json did not run")
	}
	if _, err := os.Stat(filepath.Join(r.Enter, "BAD_FROM_BRANCH")); !os.IsNotExist(err) {
		t.Fatal("branch's worktree.json ran instead of main checkout's")
	}
}

func TestWorktreeTimeoutCancelsCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep")
	}
	ctx := context.Background()
	repo := initRepo(t)
	writeProjectFile(t, repo, `{"setup":["sleep 20"],"timeout_seconds":1}`)
	_, gate := trustEnv(t)
	mainRoot, _, _ := MainCheckout(ctx, repo)
	gate.Set(mainRoot, trust.Full, true)
	start := time.Now()
	r := CommandWith(ctx, repo, "new feat/slow-setup", CommandOpts{Gate: gate})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "timed out") {
		t.Fatalf("timeout error = %+v, want timed out", r.Err)
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("timeout took %v, command was not killed at 1s", time.Since(start))
	}
}

func TestWorktreeSetupContextCancellationKillsGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	repo := initRepo(t)
	writeProjectFile(t, repo, `{"setup":["sleep 30"],"timeout_seconds":600}`)
	_, gate := trustEnv(t)
	mainRoot, _, _ := MainCheckout(context.Background(), repo)
	gate.Set(mainRoot, trust.Full, true)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	r := CommandWith(ctx, repo, "new feat/cancel-setup", CommandOpts{Gate: gate})
	if r.Err == nil {
		t.Fatal("cancelled setup returned nil error")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("cancellation took %v, child group not killed promptly", d)
	}
}
