//go:build unix

package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func bashRun(t *testing.T, b Bash, input map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(input)
	out, err := b.Run(context.Background(), raw)
	if err != nil {
		t.Fatalf("bash %v: %v", input, err)
	}
	return out
}

func jobRun(t *testing.T, jobs *Jobs, input string) string {
	t.Helper()
	out, err := JobTool{Jobs: jobs}.Run(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("job %s: %v", input, err)
	}
	return out
}

func TestBashStdinIsFedToTheCommand(t *testing.T) {
	out := bashRun(t, Bash{Root: t.TempDir()}, map[string]any{"command": `read a; read b; echo "$b-$a"`, "stdin": "x\ny\n"})
	if !strings.Contains(out, "y-x") {
		t.Fatalf("got %q", out)
	}
}

// A model-run command must not share janetcode's terminal: one that
// opened /dev/tty to ask for a password used to stop on SIGTTIN and sit
// there until the timeout. (Python is
// asked for the session: macOS's ps does not know it.)
func TestBashCommandsHaveNoControllingTerminal(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	out := bashRun(t, Bash{Root: t.TempDir()}, map[string]any{"command": `test "$(python3 -c 'import os; print(os.getsid(0))')" = "$$" && echo own-session; (exec </dev/tty) 2>/dev/null || echo no-tty`})
	if !strings.Contains(out, "own-session") || !strings.Contains(out, "no-tty") {
		t.Fatalf("command shares a session or has a terminal: %q", out)
	}
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	job, err := jobs.Start(t.TempDir(), `test "$(python3 -c 'import os; print(os.getsid(0))')" = "$$" && echo own-session`)
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := jobs.Wait(context.Background(), job.ID); j.Exit != 0 {
		o, _ := jobs.Output(job.ID, 0)
		t.Fatalf("background job shares a session: %q", o)
	}
}

func needsProc(t *testing.T) {
	if runtime.GOOS != "linux" || !stdinWatchable() {
		t.Skip("reads of stdin are only seen through Linux /proc")
	}
}

var jobIDRe = regexp.MustCompile(`background job (\d+)`)

func TestBashPromptingCommandBecomesAJobToAnswer(t *testing.T) {
	needsProc(t)
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	b := Bash{Root: t.TempDir(), Jobs: jobs}
	start := time.Now()
	out := bashRun(t, b, map[string]any{"command": `echo working; printf 'Name? '; read n; printf 'Age? '; read a; echo "$n is $a"`})
	if time.Since(start) > 10*time.Second {
		t.Fatalf("took %s to notice the prompt", time.Since(start))
	}
	if !strings.Contains(out, "waiting for input") || !strings.Contains(out, "Name?") {
		t.Fatalf("not reported as waiting: %q", out)
	}
	m := jobIDRe.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no job id in %q", out)
	}
	id, _ := strconv.Atoi(m[1])
	reply := jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":"Ann"}`, id))
	if !strings.Contains(reply, "Age?") {
		t.Fatalf("answer did not bring the next question: %q", reply)
	}
	reply = jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":"30"}`, id))
	if !strings.Contains(reply, "Ann is 30") {
		t.Fatalf("second answer: %q", reply)
	}
	j, _ := jobs.Wait(context.Background(), id)
	if j.Exit != 0 {
		t.Fatalf("job exit %d", j.Exit)
	}
}

// A command that reads stdin without asking anything — a filter — still
// gets its end-of-file, promptly, and is not turned into a job.
func TestBashReadWithoutPromptGetsEOF(t *testing.T) {
	needsProc(t)
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	start := time.Now()
	out := bashRun(t, Bash{Root: t.TempDir(), Jobs: jobs}, map[string]any{"command": `cat; wc -l; echo done`})
	if !strings.Contains(out, "done") || strings.Contains(out, "waiting") {
		t.Fatalf("got %q", out)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("EOF took %s", d)
	}
	if len(jobs.List()) != 0 {
		t.Fatal("a filter became a job")
	}
}

// With nobody to answer (no jobs registry), a prompt gets EOF and the
// result says why the command failed.
func TestBashPromptWithoutJobsSaysItReadStdin(t *testing.T) {
	needsProc(t)
	out := bashRun(t, Bash{Root: t.TempDir()}, map[string]any{"command": `printf 'Continue? [y/N] '; read x`})
	if !strings.Contains(out, "read its standard input") {
		t.Fatalf("got %q", out)
	}
}

func TestBashPromptAdoptionFailureGetsEOF(t *testing.T) {
	needsProc(t)
	jobs := &Jobs{Dir: "/dev/null/jobs"}
	b := Bash{Root: t.TempDir(), Jobs: jobs, DefaultTimeout: 2 * time.Second}
	out := bashRun(t, b, map[string]any{"command": `printf 'Continue? [y/N] '; read x`})
	if strings.Contains(out, "timed out") || !strings.Contains(out, "[exit code 1]") {
		t.Fatalf("got %q", out)
	}
}

func TestInteractiveJobRunsOnATerminal(t *testing.T) {
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	b := Bash{Root: t.TempDir(), Jobs: jobs}
	// The secret is read from /dev/tty with echo off, the way ssh-keygen
	// and sudo ask; only a job on a terminal can answer that.
	out := bashRun(t, b, map[string]any{"interactive": true, "command": `test -t 0 && echo on-a-terminal; stty -echo; printf 'Secret: '; read s </dev/tty; stty echo; echo; echo "got ${#s} chars"; printf 'Again? '; read r; echo "again=$r"`})
	if !strings.Contains(out, "interactive job") || !strings.Contains(out, "on-a-terminal") || !strings.Contains(out, "Secret:") {
		t.Fatalf("start: %q", out)
	}
	id, _ := strconv.Atoi(regexp.MustCompile(`interactive job (\d+)`).FindStringSubmatch(out)[1])
	reply := jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":"hunter2"}`, id))
	if !strings.Contains(reply, "got 7 chars") || strings.Contains(reply, "hunter2") {
		t.Fatalf("secret answer: %q", reply)
	}
	reply = jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":""}`, id))
	if !strings.Contains(reply, "again=") {
		t.Fatalf("enter: %q", reply)
	}
	j, _ := jobs.Wait(context.Background(), id)
	o, _ := jobs.Output(id, 0)
	if j.Exit != 0 || strings.Contains(o, "\r") || strings.Contains(o, "\x1b") {
		t.Fatalf("exit %d, log %q", j.Exit, o)
	}
}

func TestJobStdinEnterAndEOF(t *testing.T) {
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	job, err := jobs.Start(t.TempDir(), `read x; echo "[$x]"; cat; echo end`)
	if err != nil {
		t.Fatal(err)
	}
	if r := jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":""}`, job.ID)); !strings.Contains(r, "[]") {
		t.Fatalf("empty text did not press Enter: %q", r)
	}
	r := jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":"last line","eof":true}`, job.ID))
	if !strings.Contains(r, "last line") || !strings.Contains(r, "end") {
		t.Fatalf("eof: %q", r)
	}
	if _, err := (JobTool{Jobs: jobs}).Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"action":"stdin","id":%d}`, job.ID))); err == nil {
		t.Fatal("stdin with neither text nor eof was accepted")
	}
}

func TestTermText(t *testing.T) {
	for in, want := range map[string]string{
		"a\r\nb\r\n":             "a\nb\n",
		"\x1b[31mred\x1b[0m\r\n": "red\n",
		"10%\r50%\r100%\r\ndone": "100%\ndone",
		"plain":                  "plain",
	} {
		if got := termText(in); got != want {
			t.Errorf("termText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLooksLikePrompt(t *testing.T) {
	for _, c := range []struct {
		out    string
		strong bool
		want   bool
	}{
		{"Name? ", false, true},
		{"package name: (demo) ", false, true},
		{"Overwrite? [y/N] ", false, true},
		{"Building: ", false, true},
		{"compiling 12 files", false, false},
		{"done\n", false, false},
		{"Enter your name:\n", true, true},
		{"loaded 3 items\n", true, false},
		{"> ", true, true},
		{"\x1b[1mproceed?\x1b[0m ", false, true},
	} {
		if got := looksLikePrompt(c.out, c.strong); got != c.want {
			t.Errorf("looksLikePrompt(%q, %v) = %v", c.out, c.strong, got)
		}
	}
}

// node waits on its input in epoll, not read: the weaker signal, which
// counts only after a quiet spell with a prompt on screen.
func TestBashEventLoopPromptIsSeen(t *testing.T) {
	needsProc(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	out := bashRun(t, Bash{Root: t.TempDir(), Jobs: jobs}, map[string]any{"command": `node -e "require('readline').createInterface({input:process.stdin,output:process.stdout}).question('package name: (demo) ',a=>{console.log('name='+(a||'demo'));process.exit(0)})"`})
	if !strings.Contains(out, "waiting for input") || !strings.Contains(out, "package name:") {
		t.Fatalf("node prompt not seen: %q", out)
	}
	id, _ := strconv.Atoi(jobIDRe.FindStringSubmatch(out)[1])
	if r := jobRun(t, jobs, fmt.Sprintf(`{"action":"stdin","id":%d,"text":""}`, id)); !strings.Contains(r, "name=demo") {
		t.Fatalf("enter took no default: %q", r)
	}
}

// startForeground runs a foreground bash call with input registered with
// run, and returns once it is registered, with the channel its result
// arrives on.
func startForeground(t *testing.T, b Bash, run *Running, input map[string]any) <-chan string {
	t.Helper()
	b.Running = run
	ch := make(chan string, 1)
	go func() {
		raw, _ := json.Marshal(input)
		out, err := b.Run(context.Background(), raw)
		if err != nil {
			out = "error: " + err.Error()
		}
		ch <- out
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(run.List()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the command never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ch
}

// A line the user types into a running foreground command reaches its
// read, where it used to get EOF.
func TestForegroundCommandTakesTypedInput(t *testing.T) {
	needsProc(t)
	run := &Running{}
	ch := startForeground(t, Bash{Root: t.TempDir()}, run, map[string]any{"command": `sleep 1; read -r x; echo "got:$x"`, "timeout_ms": 20000})
	fg := run.List()[0]
	if !fg.Input {
		t.Fatalf("a command with a held-open stdin does not say it takes input: %+v", fg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := run.WriteInput(ctx, fg.ID, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if out := <-ch; !strings.Contains(out, "got:hunter2") {
		t.Fatalf("got %q", out)
	}
}

// Once the watcher has given the command its EOF, typing is refused with
// a reason rather than written to a closed pipe, and a finished command
// refuses too.
func TestForegroundInputRefusedWhenClosed(t *testing.T) {
	needsProc(t)
	run := &Running{}
	ch := startForeground(t, Bash{Root: t.TempDir()}, run, map[string]any{"command": `cat; sleep 1; echo done`, "timeout_ms": 20000})
	id := run.List()[0].ID
	deadline := time.Now().Add(5 * time.Second)
	for l := run.List(); len(l) > 0 && l[0].Input; l = run.List() {
		if time.Now().After(deadline) {
			t.Fatal("cat never got its EOF")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := run.WriteInput(context.Background(), id, "late"); !errors.Is(err, ErrInputClosed) {
		t.Fatalf("err = %v, want ErrInputClosed", err)
	}
	if out := <-ch; strings.Contains(out, "late") || !strings.Contains(out, "done") {
		t.Fatalf("got %q", out)
	}
	if err := run.WriteInput(context.Background(), id, "x"); err == nil {
		t.Fatal("a finished command took input")
	}
}

// A command given its stdin up front has no pipe to type into, and says
// so rather than offering one.
func TestForegroundInputRefusedWithStdinGiven(t *testing.T) {
	needsProc(t)
	run := &Running{}
	ch := startForeground(t, Bash{Root: t.TempDir()}, run, map[string]any{"command": `read -r x; sleep 1; echo "got:$x"`, "stdin": "given\n", "timeout_ms": 20000})
	fg := run.List()[0]
	if fg.Input {
		t.Fatalf("stdin given up front, yet the command offers input: %+v", fg)
	}
	if err := run.WriteInput(context.Background(), fg.ID, "typed"); err == nil {
		t.Fatal("a command with its stdin given took typed input")
	}
	if out := <-ch; !strings.Contains(out, "got:given") {
		t.Fatalf("got %q", out)
	}
}

// A command that asked a question became a job: its stdin is the job's,
// and the foreground write says so instead of racing the job tool.
func TestForegroundInputAfterPromptIsHanded(t *testing.T) {
	needsProc(t)
	jobs := &Jobs{Dir: t.TempDir()}
	defer jobs.KillAll()
	run := &Running{}
	ch := startForeground(t, Bash{Root: t.TempDir(), Jobs: jobs}, run, map[string]any{"command": `printf 'Password: '; read -r x; echo "got:$x"`, "timeout_ms": 20000})
	id := run.List()[0].ID
	if out := <-ch; !strings.Contains(out, "waiting for input") {
		t.Fatalf("got %q", out)
	}
	if err := run.WriteInput(context.Background(), id, "x"); err == nil {
		t.Fatal("a promoted command still took foreground input")
	}
	list := jobs.Running()
	if len(list) != 1 || !jobs.AcceptsInput(list[0].ID) {
		t.Fatalf("the promoted job does not accept input: %+v", list)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := jobs.Write(ctx, list[0].ID, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Wait(ctx, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if jobs.AcceptsInput(list[0].ID) {
		t.Fatal("a finished job still accepts input")
	}
	if out, _ := jobs.Output(list[0].ID, 0); !strings.Contains(out, "got:s3cret") {
		t.Fatalf("job output %q", out)
	}
}

// A command the user ran at the keyboard keeps its prompt open for them:
// it used to get EOF before anyone could press a key.
func TestUserAnswersPromptWaitsForTypedLine(t *testing.T) {
	needsProc(t)
	run := &Running{}
	ch := startForeground(t, Bash{Root: t.TempDir(), UserAnswers: true}, run, map[string]any{"command": `printf 'Password: '; read -r x; echo "got:$x"`, "timeout_ms": 20000})
	id := run.List()[0].ID
	// Well past the watcher's quiet spell, when EOF used to come.
	time.Sleep(1500 * time.Millisecond)
	if l := run.List(); len(l) != 1 || !l[0].Input {
		t.Fatalf("the prompt did not wait for the user: %+v", l)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := run.WriteInput(ctx, id, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if out := <-ch; !strings.Contains(out, "got:hunter2") {
		t.Fatalf("got %q", out)
	}
}

// Waiting for the user is only for a question: a filter still gets its
// EOF at once, and an unanswered prompt still ends at the timeout.
func TestUserAnswersKeepsEOFAndTimeout(t *testing.T) {
	needsProc(t)
	start := time.Now()
	out := bashRun(t, Bash{Root: t.TempDir(), UserAnswers: true}, map[string]any{"command": `cat; echo done`})
	if !strings.Contains(out, "done") || time.Since(start) > 5*time.Second {
		t.Fatalf("a filter waited: %q after %s", out, time.Since(start))
	}
	start = time.Now()
	out = bashRun(t, Bash{Root: t.TempDir(), UserAnswers: true}, map[string]any{"command": `printf 'Continue? '; read -r x; echo "got:$x"`, "timeout_ms": 1500})
	if strings.Contains(out, "got:") || time.Since(start) > 10*time.Second {
		t.Fatalf("an unanswered prompt did not end at the timeout: %q after %s", out, time.Since(start))
	}
}

// The same for a command that stopped to ask something: it gets end of
// file instead of an answer, and what it does next is still bounded.
func TestAFailedMoveOfAWaitingCommandStillTimesOut(t *testing.T) {
	needsProc(t)
	b := Bash{Root: t.TempDir(), Jobs: brokenJobs(t)}
	ch := make(chan string, 1)
	go func() {
		out, err := b.Run(context.Background(), json.RawMessage(`{"command":"printf 'Password: '; read -r x; echo \"got:$x\"; sleep 30","timeout_ms":6000}`))
		ch <- fmt.Sprint(out, err)
	}()
	select {
	case out := <-ch:
		// "got:" says the move was tried and failed: only then is the pipe
		// closed under the read.
		if !strings.Contains(out, "got:") || !strings.Contains(out, "timed out after 6s") {
			t.Fatalf("result = %q", out)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the command was still running 20s later")
	}
}

// What is typed into a program that is no shell is that program's
// language: a > in a query writes no file.
func TestStdinToANonShellIsNotReadAsShell(t *testing.T) {
	needsProc(t)
	root := t.TempDir()
	jobs := &Jobs{Dir: t.TempDir()}
	t.Cleanup(jobs.KillAll)
	b := Bash{Root: root, Jobs: jobs}
	for _, command := range []string{"cat", "sh", "$SHELL", "make shell"} {
		in, _ := json.Marshal(map[string]any{"command": command, "background": true})
		if _, err := b.Run(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	jt := JobTool{Jobs: jobs, Root: root}
	for _, c := range []struct {
		id   int
		text string
		ask  bool
	}{
		{1, "SELECT * FROM t WHERE a > 5;", false},
		{1, "def f(x): return x >= 2", false},
		{1, "rm -rf /", true},
		{1, "echo x > /etc/passwd", true},
		{2, "echo x > out.txt", true},
		{3, "echo x > out.txt", true},
		{4, "echo x > out.txt", true}, // a target can start a shell
		{9, "echo x > out.txt", true}, // no such job: judged as a shell
	} {
		in, _ := json.Marshal(map[string]any{"action": "stdin", "id": c.id, "text": c.text})
		if ask, why := jt.Guard(in); ask != c.ask {
			t.Errorf("job %d, %q: ask = %v (%s), want %v", c.id, c.text, ask, why, c.ask)
		}
	}
}

// A program may read its input on another thread than its first (a Python
// thread, a Java main). It is seen all the same; one whose thread reads
// some other pipe is not taken for it.
func TestBashSeesAReadOnAnotherThread(t *testing.T) {
	needsProc(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	run := func(body string) (string, time.Duration) {
		jobs := &Jobs{Dir: t.TempDir()}
		t.Cleanup(func() { jobs.KillAll() })
		start := time.Now()
		out := bashRun(t, Bash{Root: t.TempDir(), Jobs: jobs}, map[string]any{"timeout_ms": 8000,
			"command": "python3 -c '\nimport threading, sys, os\ndef f():\n " + body + "\nt = threading.Thread(target=f); t.start(); t.join()'"})
		return out, time.Since(start)
	}
	if out, took := run(`print("read", len(sys.stdin.read()))`); !strings.Contains(out, "read 0") || took > 6*time.Second {
		t.Errorf("a silent read took %v: %q", took, out)
	}
	if out, _ := run(`input("Name: ")`); !jobIDRe.MatchString(out) {
		t.Errorf("a question asked on a thread was not handed on: %q", out)
	}
	if out, _ := run(`r, w = os.pipe(); threading.Timer(2, lambda: os.write(w, b"x")).start(); sys.stdout.write("Working:"); sys.stdout.flush(); os.read(r, 1); print("done")`); !strings.Contains(out, "Working:done") {
		t.Errorf("a read of another pipe was taken for one of stdin: %q", out)
	}
}
