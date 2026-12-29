package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xmonader/janetcode/internal/pipewrite"
	"github.com/xmonader/janetcode/internal/procgroup"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// Job is one background command.
type Job struct {
	ID      int
	Command string
	Pid     int
	Started time.Time
	Ended   time.Time
	Exit    int
	Done    bool
	// Killed is set when Kill stopped the job, so an observer can tell a
	// job that was stopped from one that failed on its own.
	Killed bool
	// TimedOut marks a foreground command moved here when it reached its
	// timeout (see bash_timeout.go).
	TimedOut bool
	OutPath  string
	// notified is set once Finished reported the job.
	notified bool
	cmd      *exec.Cmd
	done     chan struct{}
	// stdin is the write end of the pipe attached to the process.
	// Background jobs get one so a later Write can drive them; a
	// one-shot bash call still uses EOF (cmd.Stdin = nil).
	stdin io.WriteCloser
	// stdinErr is why stdin was taken away, when it was taken away for a
	// reason the caller needs to hear: an abandoned write left part of a
	// line in the pipe, so this job can never be written to again
	// without splicing one command onto another.
	stdinErr error
	// Terminal is set for a job running on a pseudo-terminal
	// (interactive: true): its log holds what a terminal would show,
	// carriage returns and escapes included, and Enter is a carriage
	// return.
	Terminal bool
	// Note says something about how the job was started that its caller
	// should hear, such as a terminal that was asked for and could not
	// be had.
	Note string
}

// JobOptions are the ways a job can be started.
type JobOptions struct {
	// Terminal runs the command on a pseudo-terminal, for programs that
	// only prompt, or only prompt properly, when they have one.
	Terminal bool
}

// Jobs runs commands detached from the tool call that started them and
// remembers their state until the session ends.
type Jobs struct {
	// Dir holds output files; empty means the OS temp directory.
	Dir string
	// Sandbox, when enabled, wraps local commands the same way Bash does.
	Sandbox *shell.Sandbox
	mu      sync.Mutex
	// timedOutMu makes counting and adding a moved command one step.
	timedOutMu sync.Mutex
	jobs       []*Job
	next       int
	// observers hear of every job as it starts and as it ends.
	observers map[int]func(Job)
	nextObs   int
}

// Observe registers fn to be called with a copy of each job when it starts
// (Done false) and when it ends (Done true), and returns the function that
// removes it. A headless run reports jobs on its event stream this way
// without polling the registry. fn runs on the starting or reaping
// goroutine, outside the registry lock, so it may call back into Jobs.
func (j *Jobs) Observe(fn func(Job)) (stop func()) {
	if j == nil {
		return func() {}
	}
	j.mu.Lock()
	if j.observers == nil {
		j.observers = map[int]func(Job){}
	}
	j.nextObs++
	key := j.nextObs
	j.observers[key] = fn
	j.mu.Unlock()
	return func() {
		j.mu.Lock()
		delete(j.observers, key)
		j.mu.Unlock()
	}
}

// notify tells the observers about job. It copies the job under the lock.
func (j *Jobs) notify(job *Job) {
	j.mu.Lock()
	snap := *job
	fns := make([]func(Job), 0, len(j.observers))
	for _, fn := range j.observers {
		fns = append(fns, fn)
	}
	j.mu.Unlock()
	for _, fn := range fns {
		fn(snap)
	}
}

// Running returns the jobs that have not ended, oldest first.
func (j *Jobs) Running() []Job {
	var out []Job
	for _, job := range j.List() {
		if !job.Done {
			out = append(out, job)
		}
	}
	return out
}

// AcceptsInput reports whether job id is running with a stdin that can
// still be written to, so a caller offering to type into it does not
// offer a job that would only refuse.
func (j *Jobs) AcceptsInput(id int) bool {
	job := j.find(id)
	if job == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return !job.Done && job.stdin != nil && job.stdinErr == nil && !processDone(job.cmd)
}

// Start launches the command in its own process group with output going
// to a file, and returns immediately.
func (j *Jobs) Start(root, command string) (*Job, error) {
	return j.StartOn(nil, root, command)
}

// StartOn is Start on a workspace: a remote host runs the command through
// ssh or docker exec, as a local process the job can still kill.
func (j *Jobs) StartOn(ws *Workspace, root, command string) (*Job, error) {
	return j.StartWith(ws, root, command, JobOptions{})
}

// StartWith is StartOn with options.
func (j *Jobs) StartWith(ws *Workspace, root, command string, opts JobOptions) (*Job, error) {
	if j == nil {
		return nil, errors.New("background jobs are not available")
	}
	dir := j.Dir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "janetcode-jobs")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.next++
	id := j.next
	j.mu.Unlock()
	out, err := os.CreateTemp(dir, fmt.Sprintf("job-%d-*.log", id))
	if err != nil {
		return nil, err
	}
	// Not the caller's context: a background job outlives the tool call
	// that started it, and is stopped through Kill rather than by the
	// turn ending.
	cmd, err := localShell(context.Background(), ws, j.Sandbox, root, command)
	if err != nil {
		out.Close()
		os.Remove(out.Name())
		return nil, err
	}
	guard := sandboxGitGuard(ws, j.Sandbox, root)
	if opts.Terminal {
		if job, err := j.startTerminal(id, command, cmd, out, guard); err == nil || !errors.Is(err, errNoTerminal) {
			return job, err
		}
		// No pseudo-terminal here (Windows): a pipe is the next best
		// thing, and most prompts still work on one.
		job, err := j.startPipe(id, command, cmd, out, guard)
		if job != nil {
			job.Note = "no terminal is available on this system, so the job reads a pipe instead; a program that insists on a terminal may not prompt"
		}
		return job, err
	}
	return j.startPipe(id, command, cmd, out, guard)
}

// startPipe starts a job whose stdin is a pipe janetcode writes to.
func (j *Jobs) startPipe(id int, command string, cmd *exec.Cmd, out *os.File, guard *shell.GitGuard) (*Job, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		out.Close()
		os.Remove(out.Name())
		return nil, err
	}
	// *os.File stdin is handed to the child directly. io.Pipe would make
	// Wait hang on a copy goroutine until we closed the write end.
	cmd.Stdout, cmd.Stderr, cmd.Stdin = out, out, pr
	if err := procgroup.Start(cmd); err != nil {
		pw.Close()
		pr.Close()
		out.Close()
		os.Remove(out.Name())
		return nil, fmt.Errorf("start: %w", err)
	}
	pr.Close() // parent copy; the child holds the read end
	job := &Job{ID: id, Command: command, Pid: cmd.Process.Pid, Started: time.Now(), OutPath: out.Name(), cmd: cmd, done: make(chan struct{}), stdin: pw}
	j.mu.Lock()
	j.jobs = append(j.jobs, job)
	j.mu.Unlock()
	j.notify(job)
	go j.reap(job, cmd.Wait, func() {
		if note := guard.Restore(); note != "" {
			fmt.Fprintf(out, "\n%s\n", note)
		}
		out.Close()
	})
	return job, nil
}

// reap waits for a started job to end and records how it ended. cleanup
// runs after the wait and before the job is marked done.
func (j *Jobs) reap(job *Job, wait func() error, cleanup func()) {
	{
		err := wait()
		cleanup()
		j.mu.Lock()
		if job.stdin != nil {
			_ = job.stdin.Close()
			job.stdin = nil
		}
		job.Done, job.Ended = true, time.Now()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			job.Exit = ee.ExitCode()
			if job.Exit == -1 {
				job.Exit = signalExitCode(ee)
			}
		} else if err != nil {
			job.Exit = 1
		}
		j.mu.Unlock()
		// Observers hear of the end before waiters wake, so a waiter that
		// goes on to close its stream has seen every end line.
		j.notify(job)
		close(job.done)
	}
}

// Adopt takes over a command that is already running in the foreground:
// its output starts going to a job log from the beginning, and it becomes
// a job like one started with background: true. wait is the channel the
// caller's own Wait goroutine will send the command's result on, so the
// process is waited for exactly once.
func (j *Jobs) Adopt(command string, cmd *exec.Cmd, out *swapBuffer, wait <-chan error) (*Job, error) {
	return j.AdoptWith(command, cmd, out, wait, nil)
}

// AdoptWith is Adopt for a command whose stdin is a pipe the caller holds
// the write end of: the job takes it, so the job tool can write to it.
func (j *Jobs) AdoptWith(command string, cmd *exec.Cmd, out *swapBuffer, wait <-chan error, stdin io.WriteCloser) (*Job, error) {
	if j == nil {
		return nil, errors.New("background jobs are not available")
	}
	dir := j.Dir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "janetcode-jobs")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.next++
	id := j.next
	j.mu.Unlock()
	f, err := os.CreateTemp(dir, fmt.Sprintf("job-%d-*.log", id))
	if err != nil {
		return nil, err
	}
	if err := out.attach(f); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	job := &Job{ID: id, Command: command, Pid: pid, Started: time.Now(), OutPath: f.Name(), cmd: cmd, done: make(chan struct{})}
	if stdin != nil && !isNilFile(stdin) {
		job.stdin = stdin
	}
	j.mu.Lock()
	j.jobs = append(j.jobs, job)
	j.mu.Unlock()
	j.notify(job)
	go func() {
		err := <-wait
		f.Close()
		j.mu.Lock()
		if job.stdin != nil {
			_ = job.stdin.Close()
			job.stdin = nil
		}
		job.Done, job.Ended = true, time.Now()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			job.Exit = ee.ExitCode()
			if job.Exit == -1 {
				job.Exit = signalExitCode(ee)
			}
		} else if err != nil {
			job.Exit = 1
		}
		j.mu.Unlock()
		j.notify(job)
		close(job.done)
	}()
	return job, nil
}

// List returns every job, oldest first, as copies.
func (j *Jobs) List() []Job {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Job, 0, len(j.jobs))
	for _, job := range j.jobs {
		out = append(out, *job)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Get returns a copy of one job.
func (j *Jobs) Get(id int) (Job, bool) {
	job := j.find(id)
	if job == nil {
		return Job{}, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return *job, true
}

func (j *Jobs) find(id int) *Job {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, job := range j.jobs {
		if job.ID == id {
			return job
		}
	}
	return nil
}

// errUserNote ends a Wait because the user sent the turn a note.
var errUserNote = errors.New("the user sent a message")

// Wait blocks until the job ends, the context is done, or a note from the
// user is waiting (see WithUserNote). The job is left as it is.
func (j *Jobs) Wait(ctx context.Context, id int) (Job, error) {
	job := j.find(id)
	if job == nil {
		return Job{}, fmt.Errorf("no job %d", id)
	}
	select {
	case <-job.done:
	case <-ctx.Done():
		return Job{}, ctx.Err()
	case <-userNote(ctx):
		select {
		case <-job.done: // it ended too: report that
		default:
			return Job{}, errUserNote
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return *job, nil
}

// Kill stops a running job's whole process group.
//
// The job's Done flag is not on its own enough to say the job is still
// running. It is set by the goroutine waiting on the command, after
// cmd.Wait has returned — that is, after the process has been reaped and
// its pid handed back to the kernel to give to somebody else. A kill that
// arrived in that window signalled a process group that was no longer
// ours: SIGKILL to whatever tree had just been handed the recycled
// number. So the process itself is asked too, under the lock, and a job
// that has already been reaped is reported as finished, not signalled.
func (j *Jobs) Kill(id int) error {
	job := j.find(id)
	if job == nil {
		return fmt.Errorf("no job %d", id)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if job.Done || processDone(job.cmd) {
		return fmt.Errorf("job %d already finished", id)
	}
	if job.stdin != nil {
		_ = job.stdin.Close()
		job.stdin = nil
	}
	job.Killed = true
	if job.cmd.Cancel != nil {
		return job.cmd.Cancel()
	}
	return job.cmd.Process.Kill()
}

// Write sends a line to a running job's stdin. A missing trailing newline
// is added so a typed line is a line. One-shot bash calls still get EOF
// on stdin; only background jobs have a pipe. The write is bounded by
// ctx: a pipe write has no deadline, and a job that stopped reading
// (its 64 KB buffer full) would otherwise park the caller forever — the
// job tool runs in the parallel read-only batch, so that was a hung
// turn. A write abandoned this way stays parked until the job reads or
// is killed (Kill closes the pipe, which errors it out).
//
// An empty line is a line: pressing Enter to take a prompt's default is
// most of what answering an installer is. On a terminal job the line ends
// with a carriage return, which is what the Enter key sends — a program
// in raw mode (a node prompt, a menu) looks for exactly that.
func (j *Jobs) Write(ctx context.Context, id int, data string) error {
	data = strings.TrimSuffix(strings.TrimSuffix(data, "\n"), "\r")
	if job, ok := j.Get(id); ok && job.Terminal {
		data += "\r"
	} else {
		data += "\n"
	}
	return j.WriteRaw(ctx, id, data)
}

// WriteRaw writes data to a running job's stdin as it is.
func (j *Jobs) WriteRaw(ctx context.Context, id int, data string) error {
	job := j.find(id)
	if job == nil {
		return fmt.Errorf("no job %d", id)
	}
	j.mu.Lock()
	w, done, stdinErr := job.stdin, job.Done || processDone(job.cmd), job.stdinErr
	j.mu.Unlock()
	if done {
		return fmt.Errorf("job %d already finished", id)
	}
	if stdinErr != nil {
		return stdinErr
	}
	if w == nil {
		return fmt.Errorf("job %d does not accept stdin", id)
	}
	// Bounded by ctx, and an abandoned write must not arrive later: it
	// used to complete when the job next drained stdin, so the caller was
	// told the write had failed, retried, and the job received both
	// payloads interleaved on one pipe.
	_, err := pipewrite.Write(ctx, w, []byte(data))
	var partial *pipewrite.PartialError
	if errors.As(err, &partial) {
		// The job holds the front of a line and would read the next
		// write as its tail. Close its stdin: it sees EOF, which is a
		// truthful end to its input, rather than a spliced command.
		j.mu.Lock()
		job.stdinErr = fmt.Errorf("job %d no longer accepts stdin: %w", id, partial)
		if job.stdin != nil {
			_ = job.stdin.Close()
			job.stdin = nil
		}
		err := job.stdinErr
		j.mu.Unlock()
		return err
	}
	return err
}

// KillAll stops every running job, for shutdown.
func (j *Jobs) KillAll() {
	for _, job := range j.List() {
		if !job.Done {
			_ = j.Kill(job.ID)
		}
	}
}

// maxOutputTail bounds how much of a job's log is read to answer for it.
// Nothing above asks for more than a hundred lines, and a background
// server or a verbose build writes a log with no bound on it at all.
const maxOutputTail = 1 << 20

// Output returns the last n lines of a job's output (all when n <= 0, up
// to the last maxOutputTail bytes of the log).
//
// Only the tail is read. Finished() asks every job that ended for its last
// twenty lines at each turn boundary, so reading the whole file to keep
// twenty lines of it made a chatty job — a dev server, a test loop, a
// watcher logging all session — cost its entire log in memory, twice
// over, at a moment that has nothing to do with it.
func (j *Jobs) Output(id, n int) (string, error) {
	job := j.find(id)
	if job == nil {
		return "", fmt.Errorf("no job %d", id)
	}
	f, err := os.Open(job.OutPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	start, size := int64(0), st.Size()
	if size > maxOutputTail {
		start = size - maxOutputTail
	}
	data := make([]byte, size-start)
	if _, err := f.ReadAt(data, start); err != nil && err != io.EOF {
		return "", err
	}
	if start > 0 {
		// The read began mid-line; drop the fragment.
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	s := string(data)
	if job.Terminal {
		s = termText(s)
	}
	s = strings.TrimRight(s, "\n")
	if n > 0 {
		lines := strings.Split(s, "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		s = strings.Join(lines, "\n")
	}
	return s, nil
}

// Finished returns a note for every job that ended since the last call,
// with the tail of its output, and marks them as reported.
func (j *Jobs) Finished() []string {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	var ended []*Job
	for _, job := range j.jobs {
		if job.Done && !job.notified {
			job.notified = true
			ended = append(ended, job)
		}
	}
	j.mu.Unlock()
	var notes []string
	for _, job := range ended {
		tail, _ := j.Output(job.ID, 20)
		note := job.Summary()
		if strings.TrimSpace(tail) != "" {
			note += "\nlast output:\n" + textfmt.TruncateTo(tail, 2000)
		}
		// Point the model at the log itself: the tail above is a sample,
		// and a job id is not an archive id, so expand_output cannot
		// fetch more of it.
		note += "\nfull output: " + job.OutPath
		notes = append(notes, note)
	}
	return notes
}

// Summary is one line about the job's state.
func (job Job) Summary() string {
	cmd := textfmt.ClipBytes(job.Command, 80)
	if !job.Done {
		kind := "job"
		if job.Terminal {
			kind = "interactive job"
		}
		return fmt.Sprintf("%s %d running for %s (pid %d): %s", kind, job.ID, time.Since(job.Started).Round(time.Second), job.Pid, cmd)
	}
	return fmt.Sprintf("job %d finished with exit %d after %s: %s", job.ID, job.Exit, job.Ended.Sub(job.Started).Round(time.Second), cmd)
}

// JobTool lets the model inspect, wait for and stop background jobs.
type JobTool struct {
	Jobs *Jobs
	// Root and WS are the session's directory: what is typed into a job
	// is judged against it (see Guard).
	Root string
	WS   *Workspace
}

func (JobTool) Name() string { return "job" }
func (JobTool) Description() string {
	return "Manage background jobs (bash background or interactive). list; output returns a job's last lines; wait blocks until it finishes (up to timeout_ms, or until the user sends a message); kill stops it; stdin types text and Enter (empty text: just Enter; eof: true then ends input) and returns what the job printed next. You are told when a job finishes."
}
func (JobTool) Mutating() bool { return false }

// MutatesCall is true for every action but list, output and wait. stdin
// types a line into a program the user approved once — a shell or an
// interpreter will run whatever it is sent — and kill stops a process, so
// both are asked about like the command that started the job. An input
// that does not decode, or an action this does not know, is treated as
// mutating: the permission path is the safe place for it to fail.
func (JobTool) MutatesCall(input json.RawMessage) bool {
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(input, &in) != nil {
		return true
	}
	switch in.Action {
	case "list", "output", "wait":
		return false
	}
	return true
}

// stdinText is what a stdin call types, or "" for any other call.
func (JobTool) stdinText(input json.RawMessage) string {
	var in struct {
		Action string `json:"action"`
		Text   string `json:"text"`
	}
	if json.Unmarshal(input, &in) != nil || in.Action != "stdin" {
		return ""
	}
	return in.Text
}

// Guard implements Guard with bash's rules for what is typed: a job is
// often a shell, and a command that writes outside the workspace asks
// under auto-approve whichever way it reaches one. Which directory the job
// stands in is not followed, so a write to a relative path asks too. An
// answer to an installer's question is no such command and passes.
//
// A job that is no shell reads another language, in which `a > 5` writes no
// file. There a line asks only for what is dangerous under any reading, not
// for being one the shell rules cannot judge.
func (t JobTool) Guard(input json.RawMessage) (bool, string) {
	text := t.stdinText(input)
	if text == "" {
		return false, ""
	}
	root := rootOf(t.Root, t.WS)
	if !t.toShell(input) {
		if risk, _ := shell.ClassifyFrom(text, root, "", false); risk == shell.RiskUnknown && selfModifyingCommand(text, root) == "" {
			return false, ""
		}
	}
	return Bash{Root: t.Root, WS: t.WS}.guardFrom(text, root, "", false)
}

// ownLanguage are the programs known to read a language of their own. What
// is typed into anything else may reach a shell: $SHELL, or a make target
// that starts one, does not say so.
var ownLanguage = map[string]bool{
	"python": true, "python3": true, "ipython": true, "node": true, "deno": true, "bun": true, "irb": true, "ruby": true,
	"psql": true, "mysql": true, "mariadb": true, "sqlite3": true, "redis-cli": true, "mongosh": true, "duckdb": true,
	"lua": true, "ghci": true, "iex": true, "erl": true, "julia": true, "R": true, "bc": true, "cat": true, "gdb": true, "dlv": true,
}

// shellWords are programs that hand what is typed to a shell, on this
// machine or another. One named anywhere in a command counts.
var shellWords = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "ash": true, "busybox": true,
	"pwsh": true, "powershell": true, "cmd": true, "su": true, "sudo": true, "doas": true, "ssh": true,
	"screen": true, "tmux": true, "script": true, "nix-shell": true, "chroot": true, "at": true, "xargs": true, "parallel": true,
}

// toShell reports whether the job a stdin call types into may be a shell:
// all but one whose every command is known to read its own language. A job
// that cannot be looked up counts as one.
func (t JobTool) toShell(input json.RawMessage) bool {
	var in struct {
		ID int `json:"id"`
	}
	if t.Jobs == nil || json.Unmarshal(input, &in) != nil {
		return true
	}
	job, ok := t.Jobs.Get(in.ID)
	if !ok || !shell.Understood(job.Command) {
		return true
	}
	for _, argv := range shell.Argvs(job.Command) {
		if !ownLanguage[argv[0]] && argv[0] != "cd" {
			return true
		}
	}
	return slices.ContainsFunc(strings.FieldsFunc(job.Command, func(r rune) bool { return strings.ContainsRune(" \t\n;&|()'\"`$", r) }), func(w string) bool {
		return shellWords[strings.TrimSuffix(filepath.Base(w), ".exe")]
	})
}

// Warn implements Warner with bash's warnings, for the same reason.
func (t JobTool) Warn(input json.RawMessage) string {
	text := t.stdinText(input)
	if text == "" {
		return ""
	}
	return Bash{Root: t.Root, WS: t.WS}.warnFrom(text, rootOf(t.Root, t.WS), "", false)
}

func (JobTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{
"action":{"type":"string","enum":["list","output","wait","kill","stdin"]},
"id":{"type":"integer","description":"Job id (from the bash result or list)"},
"lines":{"type":"integer","description":"For output: how many trailing lines (default 100)"},
"timeout_ms":{"type":"integer","description":"For wait: how long to wait (default 120000, max 600000)"},
"text":{"type":"string","description":"For stdin: the line to type"},
"eof":{"type":"boolean","description":"For stdin: then end the input (Ctrl-D)"}},
"required":["action"],"additionalProperties":false}`)
}

func (t JobTool) Run(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Action    string  `json:"action"`
		ID        int     `json:"id"`
		Lines     int     `json:"lines"`
		TimeoutMS int     `json:"timeout_ms"`
		Text      *string `json:"text"`
		EOF       bool    `json:"eof"`
	}
	if err := decode(input, &in); err != nil {
		return "", err
	}
	switch in.Action {
	case "list":
		jobs := t.Jobs.List()
		if len(jobs) == 0 {
			return "no background jobs", nil
		}
		var lines []string
		for _, job := range jobs {
			lines = append(lines, job.Summary())
		}
		return strings.Join(lines, "\n"), nil
	case "output":
		if in.Lines <= 0 {
			in.Lines = 100
		}
		job, ok := t.Jobs.Get(in.ID)
		if !ok {
			return "", fmt.Errorf("no job %d", in.ID)
		}
		out, err := t.Jobs.Output(in.ID, in.Lines)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(out) == "" {
			out = "(no output yet)"
		}
		return job.Summary() + "\n" + textfmt.Truncate(out), nil
	case "wait":
		timeout := clampTimeout(in.TimeoutMS, 2*time.Minute, 10*time.Minute)
		wctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		job, err := t.Jobs.Wait(wctx, in.ID)
		if errors.Is(err, context.DeadlineExceeded) {
			j, _ := t.Jobs.Get(in.ID)
			return j.Summary() + fmt.Sprintf("\n[still running after %s]", timeout), nil
		}
		if errors.Is(err, errUserNote) {
			j, _ := t.Jobs.Get(in.ID)
			return j.Summary() + "\n[still running; the user sent a message, which you get next. The job was not touched: wait again if you still need it.]", nil
		}
		if err != nil {
			return "", err
		}
		out, _ := t.Jobs.Output(in.ID, 100)
		return job.Summary() + "\n" + textfmt.Truncate(out), nil
	case "kill":
		if err := t.Jobs.Kill(in.ID); err != nil {
			return "", err
		}
		return fmt.Sprintf("job %d killed", in.ID), nil
	case "stdin":
		if in.Text == nil && !in.EOF {
			return "", fmt.Errorf("stdin needs text (empty text presses Enter) or eof: true")
		}
		from := t.Jobs.logSize(in.ID)
		if in.Text != nil {
			// A job is often a shell, and a line typed into one runs as
			// bash's command does: what bash refuses is refused here too,
			// or it could be typed into `bash` started in the background.
			// The job's directory is not kept, so the line is judged
			// without one; the refusal does not depend on it.
			if risk, why := shell.Classify(*in.Text, ""); risk == shell.RiskCatastrophic {
				return "", fmt.Errorf("refused: this command %s. janetcode never runs it, not even with auto-approve; do not retry it in another form", why)
			}
			if err := t.Jobs.Write(ctx, in.ID, *in.Text); err != nil {
				return "", err
			}
		}
		if in.EOF {
			if err := t.Jobs.CloseInput(ctx, in.ID); err != nil {
				return "", err
			}
		}
		// The answer is worth having in the same call: the next prompt,
		// or the error the answer caused. A second call to read it is a
		// round trip for every question an installer asks.
		reply := t.Jobs.Settle(ctx, in.ID, from, 5*time.Second)
		job, _ := t.Jobs.Get(in.ID)
		what := "typed into"
		if in.Text == nil {
			what = "ended the input of"
		}
		msg := fmt.Sprintf("%s job %d. ", what, in.ID)
		if strings.TrimSpace(reply) == "" {
			msg += "It has printed nothing since."
		} else {
			msg += "It printed:\n" + textfmt.TruncateTo(reply, 4000)
		}
		if job.Done {
			msg += "\n" + job.Summary()
		}
		return msg, nil
	}
	return "", fmt.Errorf("unknown action %q", in.Action)
}
