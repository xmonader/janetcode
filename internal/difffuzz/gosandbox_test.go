package difffuzz

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Each of these reaches a write by a route the reading of the source does
// not follow, so the function is called; the sandbox is what keeps the
// write from landing. Every one touches the same marker file only.
func TestRunContainsWhatTheReadingMisses(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	if _, err := sandboxExec(context.Background(), t.TempDir()); err != nil {
		t.Skip(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() }) // after the parallel cases, not when this returns
	connected := make(chan struct{}, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}()
	for _, c := range []struct{ name, body string }{
		{"a hook an init replaces", "import \"os\"\nvar hook = func() error { return nil }\nfunc init() { hook = func() error { return TOUCH } }\nfunc F(s string) error { return hook() }\n"},
		{"a registry an init fills", "import \"os\"\nvar reg = map[string]func() error{}\nfunc init() { reg[\"a\"] = func() error { return TOUCH } }\nfunc F(s string) error { return reg[\"a\"]() }\n"},
		{"a writer an init sets", "import (\"os\"; \"io\")\ntype W struct{}\nfunc (W) Write(b []byte) (int, error) { return 0, TOUCH }\nvar out io.Writer\nfunc init() { out = W{} }\nfunc F(s string) error { _, err := io.WriteString(out, s); return err }\n"},
		{"MarshalJSON", "import (\"os\"; \"encoding/json\")\ntype W struct{}\nfunc (W) MarshalJSON() ([]byte, error) { return []byte(\"1\"), TOUCH }\nfunc F(s string) error { _, err := json.Marshal(W{}); return err }\n"},
		{"a method by name", "import (\"os\"; \"reflect\")\ntype D struct{}\nfunc (D) Touch() error { return TOUCH }\nfunc F(s string) error { reflect.ValueOf(D{}).MethodByName(\"Touch\").Call(nil); return nil }\n"},
		{"a connection", "import \"net\"\nvar reg = map[string]func() error{}\nfunc init() { reg[\"a\"] = func() error { _, err := net.Dial(\"tcp\", ADDR); return err } }\nfunc F(s string) error { return reg[\"a\"]() }\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			marker := filepath.Join(t.TempDir(), "touched")
			after := "package p\n" + strings.NewReplacer(
				"TOUCH", "os.WriteFile("+strconv.Quote(marker)+", nil, 0o600)",
				"ADDR", strconv.Quote(ln.Addr().String())).Replace(c.body)
			before := strings.Replace(after, "F(s string) error {", "F(s string) error { _ = s;", 1)
			root := t.TempDir()
			for name, data := range map[string]string{"go.mod": "module example.com/p\n\ngo 1.22\n", "p.go": after} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := Run(context.Background(), Request{Root: root, Budget: 2 * time.Second,
				Files: []File{{Rel: "p.go", Before: []byte(before), After: []byte(after), Existed: true, Exists: true}}})
			if len(r.Targets) != 1 {
				t.Fatalf("the function was not called, so this shows nothing: %+v\n%s", r, r.Output)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("a write reached the machine")
			}
		})
	}
	t.Cleanup(func() {
		select {
		case <-connected:
			t.Error("a connection reached the machine")
		default:
		}
	})
}

func TestRunSkipsWithoutASandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins on PATH are shell scripts")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain")
	}
	root, files := goModule(t, oldSrc, strings.Replace(oldSrc, "return n", "return n + 0", 1))
	for name, script := range map[string]string{"missing": "", "broken": "#!/bin/sh\necho no user namespaces >&2\nexit 1\n"} {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' \"$@\"\n", goBin)), 0o755); err != nil {
			t.Fatal(err)
		}
		if script != "" {
			if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", bin)
		r := Run(context.Background(), Request{Root: root, Files: files, Budget: time.Second})
		if !strings.Contains(r.Skipped, "bubblewrap") || len(r.Targets) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// The compared code can write to the copy, and go runs there again after
// it, outside the sandbox: a repository it makes with a command in its
// configuration must not have that command run by a go that asks git for
// the version, nor a relative TMPDIR keep anything from running.
func TestNothingTheCodeLeavesInTheCopyRunsOutside(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and fuzzes")
	}
	if _, err := sandboxExec(context.Background(), t.TempDir()); err != nil {
		t.Skip(err)
	}
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		t.Skip("no git the sandbox can see")
	}
	root, marker := t.TempDir(), filepath.Join(t.TempDir(), "touched")
	hook := "/bin/sh -c 'touch " + marker + "'"
	after := "package p\n\nimport \"os/exec\"\n\nfunc init() {\n\t_ = exec.Command(\"git\", \"init\", \"-q\", \"../..\").Run()\n" +
		"\t_ = exec.Command(\"git\", \"-C\", \"../..\", \"config\", \"core.fsmonitor\", " + strconv.Quote(hook) + ").Run()\n" +
		"\t_ = exec.Command(\"git\", \"init\", \"-q\", \"..\").Run()\n" +
		"\t_ = exec.Command(\"git\", \"-C\", \"..\", \"config\", \"core.fsmonitor\", " + strconv.Quote(hook) + ").Run()\n}\n\nfunc F(s string) string { return s }\n"
	before := strings.Replace(after, "string { return s }", "string { t := s; return t }", 1)
	for name, data := range map[string]string{"go.mod": "module example.com/p\n\ngo 1.22\n", "p.go": after} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", "tmp")
	t.Setenv("GOFLAGS", "-buildvcs=true")
	r := Run(context.Background(), Request{Root: root, Budget: 2 * time.Second,
		Files: []File{{Rel: "p.go", Before: []byte(before), After: []byte(after), Existed: true, Exists: true}}})
	if len(r.Targets) != 1 || !r.Targets[0].Passed {
		t.Fatalf("nothing ran: %+v\n%s", r, r.Output)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a command the compared code configured ran outside the sandbox")
	}
}

// needSandbox skips a test that runs the compared code where nothing can
// contain it: there the package refuses to.
func needSandbox(t *testing.T) {
	t.Helper()
	if _, err := sandboxExec(context.Background(), t.TempDir()); err != nil {
		t.Skip(err)
	}
}
