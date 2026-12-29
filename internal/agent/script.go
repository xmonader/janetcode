package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/xmonader/janetcode/internal/procgroup"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// Programmatic tool calling. A model that has to read six files, keep the
// two that matter and edit one of them spends six round trips on it, and
// every round trip re-sends the whole conversation. The same work written
// as a script is one round trip: the script calls the tools, decides what
// to do with the results locally, and prints only the answer. The
// intermediate output never enters the context at all.
//
// Calls made from a script are dispatched through the same gates as calls
// made by the model — hooks, permission rules, the approval prompt, the
// diff, the event log — so a script is a way to save round trips, not a
// way around the user.

const (
	// scriptTimeout is how long a script may run before it is killed.
	scriptTimeout = 5 * time.Minute
	// scriptMaxCalls bounds a runaway loop. Fifty tool calls is far more
	// than a script that is doing something sensible needs.
	scriptMaxCalls = 50
	// scriptMaxOutput caps what a script can put into the context. The
	// whole point is that the script reduces; one that prints everything
	// it read has not reduced anything.
	scriptMaxOutput = 40_000
)

// scriptSkip are the tools a script may not call. Nesting a script inside
// a script buys nothing and makes the accounting recursive, and a subagent
// launched from a script would have no way to report to the user.
var scriptSkip = map[string]bool{"execute_code": true, "run_code": true, "workflow": true, "task": true, "send_subagent_message": true}

// Script runs a Python program that can call the session's tools.
type Script struct {
	Parent *Agent
	// Root is the directory the script runs in. /cd moves it, so it is
	// written through SetRoot and read through root().
	Root string
	// Python is the interpreter to run. Empty means look for python3.
	Python string

	mu sync.Mutex
}

// SetRoot moves the directory scripts run in.
func (s *Script) SetRoot(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Root = dir
}

func (s *Script) root() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Root
}

func (*Script) Name() string { return "execute_code" }

func (s *Script) Description() string {
	return "Run Python that calls your tools when three or more calls need filtering, loops or dependent logic. Only printed output enters your context; use ordinary calls when you need the full results. " +
		"Import from janetcode_tools: read_file(path, ...), edit_file(path, ...), grep(pattern, ...), or call(name, **kwargs) for any tool, including deferred tools and MCP names. These return display strings; plain(text) strips line gutters. " +
		"call_result(name, **kwargs) returns {text, data}; data contains structured results for supported tools, otherwise None. " +
		"Discover APIs inside a script with list_tools(query='') (up to 20 matches, with total/truncated) and describe_tool(name) (description and input_schema). Discovery does not load schemas into your context. " +
		"Use print() for concise conclusions, not raw results. Helpers: shell_quote(s), retry(fn, attempts=3); ToolError.kind distinguishes denied, unknown, limit and tool failures. " +
		fmt.Sprintf("Limits: %s, %d tool calls, %dKB output. Runs in the working directory with normal tool approvals and guards.", scriptTimeout, scriptMaxCalls, scriptMaxOutput/1000)
}

// Mutating reports true: a script is arbitrary code on the user's machine,
// the same as a shell command, whatever tools it happens to call.
func (*Script) Mutating() bool { return true }

func (*Script) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{
"code":{"type":"string","description":"The Python script. Import tools with ` + "`from janetcode_tools import read_file, grep, ...`" + ` and print your conclusion."}},
"required":["code"],"additionalProperties":false}`)
}

// Preview shows the user the code they are approving.
func (s *Script) Preview(_ context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return "", err
	}
	return in.Code, nil
}

// stubbed is one tool as a Python function: its name and the argument a
// caller most likely passes first.
type stubbed struct{ name, primary string }

// tools lists the tools a script may call, in the order they are shown to
// the model, each with its first required argument. A stub that took
// keyword arguments only made a quarter of the scripts in a measured run
// fail on read_file("path") with a TypeError, and every one of those cost
// a whole extra turn, so the first argument is positional.
func (s *Script) tools() []stubbed {
	if s.Parent == nil || s.Parent.Tools == nil {
		return nil
	}
	var out []stubbed
	for _, n := range s.Parent.Tools.Names() {
		if scriptSkip[n] || !pyName(n) || scriptHelperName(n) {
			continue
		}
		out = append(out, stubbed{name: n, primary: primaryArg(s.Parent.Tools, n)})
	}
	return out
}

// Tool names can collide with module helpers; those remain callable by name.
func scriptHelperName(name string) bool {
	if strings.HasPrefix(name, "_") || pyKeyword(name) {
		return true
	}
	switch name {
	case "call", "call_result", "list_tools", "describe_tool", "ToolError", "plain", "shell_quote", "retry":
		return true
	}
	return false
}

// primaryArg is a tool's first required argument, when it has one that can
// be a Python parameter name. It comes from the schema the model is
// already reading, so the stub and the tool cannot disagree.
func primaryArg(reg *tool.Registry, name string) string {
	t, ok := reg.Get(name)
	if !ok {
		return ""
	}
	raw := t.Schema()
	var schema struct {
		Required []string `json:"required"`
	}
	if json.Unmarshal(raw, &schema) == nil && len(schema.Required) > 0 {
		if first := schema.Required[0]; usableArg(first) {
			return first
		}
	}
	// A tool whose arguments are all optional still has a natural first
	// one: list_dir(".") is how it is called, and a stub that refuses it
	// was a quarter of the script failures in a measured run.
	if first := firstProperty(raw); usableArg(first) {
		return first
	}
	return ""
}

func usableArg(s string) bool {
	return s != "" && pyName(s) && !scriptHelperName(s) && s != "kwargs"
}

// firstProperty is the first key of the schema's properties object, in the
// order the schema declares it. Decoding into a map would lose that order,
// so the token stream is read directly.
func firstProperty(raw json.RawMessage) string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	depth := 0
	for {
		t, err := dec.Token()
		if err != nil {
			return ""
		}
		switch v := t.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		case string:
			if depth == 1 && v == "properties" {
				// The next tokens are '{' then the first key.
				if d, err := dec.Token(); err != nil {
					return ""
				} else if delim, ok := d.(json.Delim); !ok || delim != '{' {
					return ""
				}
				key, err := dec.Token()
				if err != nil {
					return ""
				}
				name, _ := key.(string)
				return name
			}
		}
	}
}

// pyKeyword guards against naming a parameter after a Python keyword.
func pyKeyword(s string) bool {
	switch s {
	case "True", "False", "None", "and", "as", "assert", "async", "await", "break", "class", "continue",
		"def", "del", "elif", "else", "except", "finally", "for", "from",
		"global", "if", "import", "in", "is", "lambda", "none", "nonlocal",
		"not", "or", "pass", "raise", "return", "try", "while", "with", "yield":
		return true
	}
	return false
}

// pyName reports whether a tool name can be a Python identifier. An MCP
// tool called "server/thing" cannot, and is reached through call() instead.
func pyName(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return false
	}
	for _, r := range s {
		if r != '_' && !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// interpreter is the Python to run, or an error explaining that there is
// none. The tool is only useful where Python 3 exists, which is nearly
// everywhere it matters, but not everywhere.
func (s *Script) interpreter() (string, error) {
	if s.Python != "" {
		return s.Python, nil
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("execute_code needs Python 3 on the PATH and there is none; use ordinary tool calls")
}

// Available reports whether Python and the active sandbox can run scripts.
// Otherwise the session offers run_code in its place.
func (s *Script) Available() bool {
	if s.Parent != nil && s.Parent.Sandbox.Enabled() {
		backend := s.Parent.Sandbox.Backend()
		if backend == "" || backend == shell.BackendDocker {
			return false
		}
	}
	_, err := s.interpreter()
	return err == nil
}

func (s *Script) Run(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return "", fmt.Errorf("bad input: %w", err)
	}
	if strings.TrimSpace(in.Code) == "" {
		return "", errors.New("code is empty")
	}
	if s.Parent == nil {
		return "", errors.New("execute_code has no agent to call tools on")
	}
	py, err := s.interpreter()
	if err != nil {
		return "", err
	}

	dir, err := os.MkdirTemp("", "janetcode-script-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	sock := filepath.Join(dir, "rpc.sock")
	if len(sock) > 100 {
		// Unix socket paths are short; fall back to the shortest place
		// there is rather than failing on a long TMPDIR.
		sock = filepath.Join(os.TempDir(), fmt.Sprintf("jc-%d.sock", time.Now().UnixNano()))
		defer os.Remove(sock)
	}
	if err := os.WriteFile(filepath.Join(dir, "janetcode_tools.py"), []byte(s.stub()), 0o600); err != nil {
		return "", err
	}
	script := filepath.Join(dir, "script.py")
	if err := os.WriteFile(script, []byte(in.Code), 0o600); err != nil {
		return "", err
	}

	// Python on Windows has no unix sockets. There the channel is a port
	// on this machine, which any program on it could reach, so a
	// connection first has to say the token only the script was given.
	network, addr, token := "unix", sock, ""
	if runtime.GOOS == "windows" {
		network, addr, token = "tcp", "127.0.0.1:0", rand.Text()
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		return "", fmt.Errorf("could not open the tool socket: %w", err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()

	srv := &rpc{parent: s.Parent, max: scriptMaxCalls, token: token}
	go srv.serve(ctx, ln)
	// No tool call the script started may still be running once this
	// returns: the model is told what the script did, and a call landing
	// after that would change the workspace behind the report.
	defer srv.shutdown()

	env := []string{
		"JANETCODE_RPC_SOCKET=" + ln.Addr().String(),
		"JANETCODE_RPC_TOKEN=" + token,
		"PYTHONPATH=" + dir,
		"PYTHONDONTWRITEBYTECODE=1",
		"PYTHONUNBUFFERED=1",
	}
	cmd, err := s.command(ctx, py, script, env)
	if err != nil {
		return "", err
	}
	// The script is code the model wrote, run on the host: it gets the
	// environment every model-run command gets, without the agent's
	// credentials. Redacting its printed output would not stop one line
	// of urllib sending the key somewhere.
	cmd.Env = append(cmd.Env, env...)
	// Supervise, not just a process group: without a bound on the pipe
	// wait, a script that started something in the background and exited
	// held the tool on the output pipe that process inherited — until it
	// ended, or for the whole timeout.
	shell.Supervise(cmd)
	stdout := scriptCapture{limit: scriptMaxOutput - 128}
	stderr := scriptCapture{limit: 4000 - 128}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := procgroup.Run(cmd)
	if errors.Is(runErr, exec.ErrWaitDelay) {
		// The script itself exited cleanly; only its pipes were cut.
		runErr = nil
	}
	ln.Close()
	srv.shutdown()

	if runErr != nil && errors.Is(ctx.Err(), context.Canceled) {
		printed := ""
		if stdout.total > 0 {
			printed = s.report(stdout.String(), "", nil, srv.count(), ctx.Err())
		}
		return tool.Cancelled(printed, ctx.Err())
	}
	return s.report(stdout.String(), stderr.String(), runErr, srv.count(), ctx.Err()), nil
}

// command builds the interpreter's process. With the sandbox on the script
// runs inside it, the same wrapping bash gets, since it is arbitrary code
// like any shell command. The docker backend runs in a separate image that
// cannot see the script, the tool socket or the environment, so there the
// script is refused rather than run on the host.
func (s *Script) command(ctx context.Context, py, script string, env []string) (*exec.Cmd, error) {
	var sb *shell.Sandbox
	if s.Parent != nil {
		sb = s.Parent.Sandbox
	}
	if !sb.Enabled() {
		cmd := exec.CommandContext(ctx, py, script)
		cmd.Dir = s.root()
		cmd.Env = shell.ScrubEnv(os.Environ())
		return cmd, nil
	}
	if sb.Backend() == shell.BackendDocker {
		return nil, errors.New("execute_code cannot run under the docker sandbox (the container cannot reach the tool socket); use ordinary tool calls, or /sandbox bwrap")
	}
	cmd, err := sb.Command(ctx, s.root(), posixQuote(py)+" "+posixQuote(script))
	if err != nil {
		return nil, fmt.Errorf("execute_code could not be sandboxed: %w", err)
	}
	return cmd, nil
}

// posixQuote wraps s in single quotes for a POSIX shell.
func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// report is what the model sees: the script's own output, the reason it
// stopped when it failed, and how many tool calls it made — the last so
// the model can see what the turn actually cost.
func (s *Script) report(stdout, stderr string, runErr error, calls int, ctxErr error) string {
	var b strings.Builder
	out := strings.TrimRight(stdout, "\n")
	if len(out) > scriptMaxOutput {
		// Both cuts are pulled back to a rune boundary: a script printing
		// anything but ASCII would otherwise put a half-written rune into
		// the conversation at each end of the gap.
		head := runeStartAtOrBefore(out, scriptMaxOutput*2/3)
		tail := runeStartAtOrBefore(out, len(out)-(scriptMaxOutput-head))
		out = out[:head] + fmt.Sprintf("\n\n... [%d bytes of output dropped; print less] ...\n\n", tail-head) + out[tail:]
	}
	if out != "" {
		b.WriteString(out)
	}
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		nl(&b)
		fmt.Fprintf(&b, "[the script was killed after %s]", scriptTimeout)
	case runErr != nil:
		nl(&b)
		b.WriteString("[the script failed: " + runErr.Error() + "]")
		if tail := strings.TrimSpace(textfmt.TruncateTo(stderr, 4000)); tail != "" {
			b.WriteString("\n" + tail)
		}
	}
	if out == "" && runErr == nil && ctxErr == nil {
		// The usual cause is a script that computed its answer and never
		// printed it: a returned or last-expression value is not shown.
		b.WriteString("(the script printed nothing: only what it prints comes back, so print() the results you need)")
	}
	nl(&b)
	fmt.Fprintf(&b, "[%s]", textfmt.Plural(calls, "tool call"))
	return b.String()
}

// runeStartAtOrBefore is i moved back until it indexes the first byte of
// a rune (or the end of the string), so a byte-budgeted cut never splits
// one.
func runeStartAtOrBefore(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	if i < 0 {
		return 0
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func nl(b *strings.Builder) {
	if b.Len() > 0 {
		b.WriteString("\n")
	}
}

// rpc dispatches the tool calls a running script makes.
type rpc struct {
	parent *Agent
	max    int
	// token, when set, is the first line every connection must send.
	token string

	mu sync.Mutex
	n  int
	// call serialises the calls themselves. The stub keeps one connection
	// behind a lock, but a script that opens a second one (a thread that
	// imports the module again, a subprocess) would otherwise reach
	// runNested from two goroutines at once — and the agent state it
	// touches, the provenance record and the per-turn mutation counters,
	// belongs to the serial half of the tool loop.
	call sync.Mutex
	// conns are the connections still open, and handlers counts the
	// goroutines serving them, so shutdown can make sure no tool call is
	// still running once the tool has reported.
	conns    map[net.Conn]bool
	closed   bool
	handlers sync.WaitGroup
}

func (r *rpc) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// track registers a connection, or reports false once shutdown has begun.
func (r *rpc) track(conn net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	if r.conns == nil {
		r.conns = map[net.Conn]bool{}
	}
	r.conns[conn] = true
	return true
}

func (r *rpc) untrack(conn net.Conn) {
	r.mu.Lock()
	delete(r.conns, conn)
	r.mu.Unlock()
}

// shutdown closes every open connection and waits for the handlers to
// return. A script that leaves a grandchild holding the socket would
// otherwise keep making tool calls after the tool that started it has
// already reported its result to the model; closing the connections is
// what makes the wait finite.
func (r *rpc) shutdown() {
	r.mu.Lock()
	r.closed = true
	for c := range r.conns {
		c.Close()
	}
	r.conns = nil
	r.mu.Unlock()
	r.handlers.Wait()
}

func (r *rpc) serve(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if !r.track(conn) {
			conn.Close()
			return
		}
		r.handlers.Add(1)
		go func() {
			defer r.handlers.Done()
			defer r.untrack(conn)
			r.handle(ctx, conn)
		}()
	}
}

func (r *rpc) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	in := bufio.NewReaderSize(conn, 1<<16)
	if r.token != "" {
		// ReadSlice, so a stranger can make this hold one buffer at most.
		line, err := in.ReadSlice('\n')
		if err != nil || subtle.ConstantTimeCompare(bytes.TrimSpace(line), []byte(r.token)) != 1 {
			return
		}
	}
	dec := json.NewDecoder(in)
	enc := json.NewEncoder(conn)
	for {
		var req struct {
			Tool      string          `json:"tool"`
			Input     json.RawMessage `json:"input"`
			Operation string          `json:"operation"`
			Query     string          `json:"query"`
		}
		if err := dec.Decode(&req); err != nil {
			return
		}
		var reply scriptReply
		switch req.Operation {
		case "":
			reply = r.dispatch(ctx, req.Tool, req.Input)
		case "list", "describe":
			reply = r.discover(req.Operation, req.Query)
			if !r.parent.Off["scrub"] {
				reply.Data, _ = redactToolDataWith(reply.Data, r.parent.vault.get().Redact)
			}
		default:
			reply = scriptReply{Error: "unknown script RPC operation", Kind: "unknown"}
		}
		if err := enc.Encode(reply); err != nil {
			return
		}
	}
}

// dispatch runs one call for the script. Everything is serialised: the
// agent's tool state is not built for a script fanning out, and a script
// that needs speed is saving round trips, not milliseconds.
func (r *rpc) dispatch(ctx context.Context, name string, input json.RawMessage) scriptReply {
	r.mu.Lock()
	if r.n >= r.max {
		r.mu.Unlock()
		return scriptReply{Error: fmt.Sprintf("this script has used its %d tool calls; do the rest in another script", r.max), Kind: "limit"}
	}
	r.n++
	n := r.n
	r.mu.Unlock()

	if scriptSkip[name] {
		return scriptReply{Error: fmt.Sprintf("%s cannot be called from a script", name), Kind: "denied"}
	}
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	r.call.Lock()
	defer r.call.Unlock()
	res, isErr, denied := r.parent.runNestedResult(ctx, fmt.Sprintf("script-%d", n), name, input)
	if isErr {
		kind := "tool"
		if denied {
			kind = "denied"
		} else if _, ok := r.parent.Tools.Get(name); !ok {
			kind = "unknown"
		}
		return scriptReply{Error: res.Text, Kind: kind}
	}
	return scriptResult(res)
}

// stub is the janetcode_tools module the script imports.
func (s *Script) stub() string {
	var b strings.Builder
	b.WriteString(scriptStub)
	tools := s.tools()
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = fmt.Sprintf("%q", t.name)
	}
	fmt.Fprintf(&b, "\n_TOOLS = [%s]\n", strings.Join(names, ", "))
	for _, t := range tools {
		fmt.Fprintf(&b, "\nif %q not in globals() and not hasattr(_builtins, %q):\n", t.name, t.name)
		if t.primary == "" {
			fmt.Fprintf(&b, "    def %s(**kwargs):\n        return call(%q, **kwargs)\n", t.name, t.name)
			continue
		}
		// The first argument may be given positionally or by name; the
		// sentinel keeps an explicit None from overriding a keyword form.
		fmt.Fprintf(&b, "    def %s(%s=_unset, **kwargs):\n        if %s is not _unset:\n            kwargs[%q] = %s\n        return call(%q, **kwargs)\n",
			t.name, t.primary, t.primary, t.primary, t.primary, t.name)
	}
	return b.String()
}

const scriptStub = `"""Tools of the janetcode session this script is running in.

Every function takes the same arguments as the tool of that name and
returns its output as a string, raising ToolError when the call fails.
"""
import json, os, shlex, socket, threading, time
import builtins as _builtins

__all__ = ["call", "call_result", "list_tools", "describe_tool", "ToolError", "plain", "shell_quote", "retry"]

_lock = threading.Lock()
_fh = None


class _Unset:
    """Sentinel for an argument that was not given at all."""


_unset = _Unset()


class ToolError(Exception):
    """A tool failure; kind describes whether retry can help."""
    def __init__(self, message, kind="tool"):
        super().__init__(message)
        self.kind = kind


def _channel():
    global _fh
    if _fh is None:
        at, token = os.environ["JANETCODE_RPC_SOCKET"], os.environ.get("JANETCODE_RPC_TOKEN")
        if token:
            host, port = at.rsplit(":", 1)
            s = socket.create_connection((host, int(port)))
        else:
            s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            s.connect(at)
        _fh = s.makefile("rwb")
        if token:
            _fh.write(token.encode() + b"\n")
    return _fh


def _request(payload):
    payload = json.dumps(payload) + "\n"
    with _lock:
        fh = _channel()
        fh.write(payload.encode())
        fh.flush()
        line = fh.readline()
    if not line:
        raise ToolError("the session closed the tool connection", "unavailable")
    reply = json.loads(line)
    if reply.get("error"):
        raise ToolError(reply["error"], reply.get("kind", "tool"))
    return reply


def call(*args, **kwargs):
    """Call a tool by exact name; return its display text."""
    if not args and "tool" in kwargs:
        args = (kwargs.pop("tool"),)
    if len(args) != 1:
        raise TypeError("call expects one positional tool name")
    return _request({"tool": args[0], "input": kwargs}).get("output", "")


def call_result(*args, **kwargs):
    """Return display text and optional machine-readable data in one execution."""
    if len(args) != 1:
        raise TypeError("call_result expects one positional tool name")
    reply = _request({"tool": args[0], "input": kwargs})
    return {"text": reply.get("output", ""), "data": reply.get("data")}


def list_tools(query=""):
    """Find up to 20 tool names/descriptions without activating schemas."""
    return _request({"operation": "list", "query": query})["data"]


def describe_tool(name):
    """Return the tool's name, description and full input_schema."""
    return _request({"operation": "describe", "query": name})["data"]


def plain(text):
    """Strip the line-number gutter read_file and grep put on every line.

    Those tools return lines as "<number>\\t<text>" so that you can cite a
    line. A script that is matching on the text itself wants this first:
    "func F()" does not start a line that reads "12\\tfunc F()".
    """
    out = []
    for line in str(text).split("\n"):
        n, tab, rest = line.partition("\t")
        out.append(rest if tab and n.strip().lstrip("-").isdigit() else line)
    return "\n".join(out)


def shell_quote(s):
    """Quote a string for safe interpolation into a shell command."""
    return shlex.quote(str(s))


def _fold(s):
    return s.lower().replace("_", "").replace("-", "").replace(".", "")


def _nearest(name):
    """The tool a misspelt name most likely meant, or None."""
    want = _fold(name)
    for t in _TOOLS:
        if _fold(t) == want:
            return t
    import difflib
    close = difflib.get_close_matches(want, [_fold(t) for t in _TOOLS], n=1, cutoff=0.75)
    if close:
        return next(t for t in _TOOLS if _fold(t) == close[0])
    return None


def __getattr__(name):
    # A name this module does not define. Python looks up dunders here
    # too (__path__, __spec__), and those must stay AttributeErrors.
    if name.startswith("_"):
        raise AttributeError(name)
    near = _nearest(name)
    hint = f"did you mean {near}()?" if near else "tools: " + ", ".join(_TOOLS)

    def missing(*args, **kwargs):
        raise ToolError(f"janetcode_tools has no tool {name!r}; {hint}", "unknown")
    return missing


def retry(fn, attempts=3, delay=1.0):
    """Retry failures with a widening pause; never retry a refusal or limit."""
    if attempts < 1:
        raise ValueError("attempts must be at least 1")
    last = None
    for i in range(attempts):
        try:
            return fn()
        except Exception as e:  # noqa: BLE001 - the point is to retry anything
            if isinstance(e, ToolError) and e.kind in ("denied", "unknown", "limit", "unavailable"):
                raise
            last = e
            if i < attempts - 1:
                time.sleep(delay * (2 ** i))
    raise last

`
