package localize

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/xmonader/janetcode/internal/procgroup"
	"github.com/xmonader/janetcode/internal/shell"
)

// Pytest is the pytest runner. It names failing tests from the FAILED and
// ERROR lines of the short summary, reruns them by node id, and learns
// which functions each test called from a small plugin (pytest_plugin.py)
// that needs only the standard library.
type Pytest struct{}

func (Pytest) Name() string { return "pytest" }

// pytestFailRe is a summary line. The node id runs to " - " (the message)
// or the line's end; its bracketed parameters may hold spaces and dashes.
var pytestFailRe = regexp.MustCompile(`(?m)^(?:FAILED|ERROR) (\S+\.py)::([^\s\[]+(?:\[.*?\])?)(?: - (.*?))?\r?$`)

//go:embed pytest_plugin.py
var pytestPlugin []byte

// Failures names the failing tests in a pytest output. A file that could
// not be collected has no test to name and is left out.
func (Pytest) Failures(output string) []Test {
	var out []Test
	seen := map[Test]bool{}
	for _, m := range pytestFailRe.FindAllStringSubmatch(output, -1) {
		if t := (Test{Pkg: m[1], Name: m[2]}); !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// pytestReasonRe is the exception a failure's message opens with.
var pytestReasonRe = regexp.MustCompile(`^(?:\w+\.)*(\w+)(?::|$)`)

// pytestReasons is the exception each failing test ended on.
func pytestReasons(output string) map[Test]string {
	out := map[Test]string{}
	for _, m := range pytestFailRe.FindAllStringSubmatch(output, -1) {
		why := ""
		if strings.HasPrefix(m[3], "assert ") {
			why = "AssertionError"
		} else if r := pytestReasonRe.FindStringSubmatch(m[3]); r != nil {
			why = r[1]
		}
		out[Test{Pkg: m[1], Name: m[2]}] = why
	}
	return out
}

const (
	pytestOK      = 0
	pytestFailed  = 1
	pytestNoMatch = 4 // a usage error, which a node id that is not there is
)

// Run reruns tests (only those). A test whose file or name is not there
// has not failed: the turn that wrote it is being taken back.
func (Pytest) Run(ctx context.Context, t Tree, tests []Test) Outcome {
	o := Outcome{Failed: map[Test]bool{}}
	want := map[Test]bool{}
	var ids, files []string
	seen := map[string]bool{}
	for _, x := range tests {
		if _, err := os.Stat(filepath.Join(t.Dir, filepath.FromSlash(x.Pkg))); err != nil {
			continue
		}
		want[x] = true
		ids = append(ids, x.Pkg+"::"+x.Name)
		if !seen[x.Pkg] {
			seen[x.Pkg] = true
			files = append(files, x.Pkg)
		}
	}
	if len(ids) == 0 {
		o.Judged = ctx.Err() == nil
		return o
	}
	out, code := pytestCmd(ctx, t, nil, ids...)
	if code == pytestNoMatch {
		// One of the names is not in its file: run the files whole.
		out, code = pytestCmd(ctx, t, nil, files...)
	}
	o.Output = out
	o.Why = pytestReasons(out)
	// Python exits 1 too when pytest itself cannot start: a failure counts
	// only when one is named.
	o.Judged = ctx.Err() == nil && (code == pytestOK || code == pytestFailed && len(o.Why) > 0)
	for f := range o.Why {
		if want[f] {
			o.Failed[f] = true
		}
	}
	return o
}

// Spectra runs the failing tests' files once with the plugin, the failing
// tests first and at most max in all.
func (Pytest) Spectra(ctx context.Context, t Tree, failing []Test, max int) ([]Spectrum, error) {
	tmp, err := os.MkdirTemp("", "janetcode-sbfl-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "janetcode_spectra.py"), pytestPlugin, 0o600); err != nil {
		return nil, err
	}
	var ids []string
	files := map[string]bool{}
	for _, x := range failing {
		ids = append(ids, x.Pkg+"::"+x.Name)
		files[x.Pkg] = true
	}
	first, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	res := filepath.Join(tmp, "out.json")
	args := []string{"-p", "janetcode_spectra"}
	for f := range files {
		args = append(args, f)
	}
	sort.Strings(args[2:])
	pytestCmd(ctx, t, []string{
		"JANETCODE_SPECTRA_ROOT=" + t.Dir, "JANETCODE_SPECTRA_OUT=" + res,
		"JANETCODE_SPECTRA_MAX=" + strconv.Itoa(max), "JANETCODE_SPECTRA_FIRST=" + string(first),
		"PYTHONPATH=" + tmp,
	}, args...)
	data, err := os.ReadFile(res)
	if err != nil {
		return nil, err
	}
	var got map[string]struct {
		Failed bool    `json:"failed"`
		Funcs  [][]any `json:"funcs"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		return nil, err
	}
	var out []Spectrum
	for id, r := range got {
		pkg, name, ok := strings.Cut(id, "::")
		if !ok {
			continue
		}
		s := Spectrum{Test: Test{Pkg: pkg, Name: name}, Failed: r.Failed}
		for _, f := range r.Funcs {
			if len(f) != 4 {
				continue
			}
			path, _ := f[0].(string)
			fn, _ := f[1].(string)
			line, _ := f[2].(float64)
			end, _ := f[3].(float64)
			s.Covered = append(s.Covered, Func{Path: path, Name: fn, Line: int(line), End: int(end)})
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Test.Pkg+out[i].Test.Name < out[j].Test.Pkg+out[j].Test.Name })
	return out, nil
}

// pytestCmd runs pytest in the copy and returns its output and exit code,
// -1 when it did not run to an exit. env is added to the environment; a
// PYTHONPATH in it goes in front of the copy's own.
func pytestCmd(ctx context.Context, t Tree, env []string, args ...string) (string, int) {
	// maxfail=0 undoes an -x in the project's own options, which would
	// stop before every named test had its say.
	args = append([]string{"-m", "pytest", "-q", "-rfE", "--tb=no", "--maxfail=0", "-p", "no:cacheprovider"}, args...)
	cmd := exec.CommandContext(ctx, pythonFor(t.Root), args...)
	shell.Supervise(cmd)
	cmd.Dir = t.Dir
	// An editable install of the project points at the real tree. The
	// copy goes first on the path, or every rerun would test that.
	path := []string{t.Dir}
	if src := filepath.Join(t.Dir, "src"); isDir(src) && !shadowsStdlib(ctx, pythonFor(t.Root), src) {
		path = []string{src, t.Dir}
	}
	base := shell.ScrubEnv(os.Environ())
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "PYTHONPATH="); ok && v != "" {
			path = append(path, v)
		}
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PYTHONPATH="); ok {
			path = append([]string{v}, path...)
		} else {
			base = append(base, kv)
		}
	}
	// Python trusts a cached .pyc whose source has the same size and the
	// same second: two subsets written in a second would run each other's
	// code. So the copy keeps none. The width keeps pytest from cutting the
	// exception off a long summary line.
	dropBytecode(t.Dir)
	cmd.Env = append(base, "JANETCODE_VERIFY=1", "PYTHONPATH="+strings.Join(path, string(os.PathListSeparator)),
		"PYTHONDONTWRITEBYTECODE=1", "COLUMNS=1000")
	out, err := procgroup.CombinedOutput(cmd)
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return string(out), pytestOK
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	return string(out), -1
}

// shadowsStdlib reports whether a directory on the path would stand in for
// a module of the standard library: a src that is a package itself, with
// a logging.py imported as src.logging, keeps pytest from starting.
func shadowsStdlib(ctx context.Context, python, dir string) bool {
	const script = "import os, sys\n" +
		"names = {os.path.splitext(n)[0] for n in os.listdir(sys.argv[1])}\n" +
		"sys.exit(bool(names & set(getattr(sys, 'stdlib_module_names', ()))))"
	var exit *exec.ExitError
	return errors.As(exec.CommandContext(ctx, python, "-I", "-c", script, dir).Run(), &exit)
}

// dropBytecode removes the project's cached bytecode from the copy. A
// virtual environment that came along keeps its own.
func dropBytecode(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if d.Name() == "__pycache__" {
			_ = os.RemoveAll(p)
			return filepath.SkipDir
		}
		if _, err := os.Stat(filepath.Join(p, "pyvenv.cfg")); err == nil {
			return filepath.SkipDir
		}
		return nil
	})
}

// pythonFor is the interpreter of the project's virtual environment, in
// the real tree (the copy leaves ignored directories out), or python3.
func pythonFor(root string) string {
	for _, env := range []string{".venv", "venv"} {
		py := filepath.Join(root, env, "bin", "python")
		if runtime.GOOS == "windows" {
			py = filepath.Join(root, env, "Scripts", "python.exe")
		}
		if st, err := os.Stat(py); err == nil && !st.IsDir() {
			return py
		}
	}
	if runtime.GOOS == "windows" {
		return "python"
	}
	return "python3"
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
