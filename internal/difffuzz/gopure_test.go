package difffuzz

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The fuzzer calls the changed function for real, on paths it made up and
// on the literals the package's tests hold, so one that writes, deletes or
// runs something must never be called, however it gets there. Each function
// here ignores its argument and touches one marker file, so that a
// regression is harmless too.
func TestRunNeverCallsWhatWritesOrRuns(t *testing.T) {
	needSandbox(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}
	marker := filepath.Join(t.TempDir(), "touched")
	m := strconv.Quote(marker)
	for name, body := range map[string]string{
		"directly":           "import \"os\"\n\nfunc F(s string) error { return os.WriteFile(" + m + ", nil, 0o600) }\n",
		"through a helper":   "import \"os\"\n\nfunc F(s string) error { return touch() }\n\nfunc touch() error { return os.WriteFile(" + m + ", nil, 0o600) }\n",
		"through a variable": "import \"os\"\n\nvar write = os.WriteFile\n\nfunc F(s string) error { return write(" + m + ", nil, 0o600) }\n",
		"through a method":   "import \"os\"\n\ntype w struct{}\n\nfunc (w) touch() error { return os.WriteFile(" + m + ", nil, 0o600) }\n\nfunc F(s string) error { return w{}.touch() }\n",
		"through a field":    "import \"os\"\n\ntype h struct{ f *os.File }\n\nvar std h\n\nfunc F(s string) error { _, err := std.f.WriteString(s); _ = os.WriteFile; return err }\n",
		"under another name": "import sys \"os\"\n\nfunc F(s string) error { return sys.WriteFile(" + m + ", nil, 0o600) }\n",
		"through a dot":      "import . \"os\"\n\nfunc F(s string) error { return WriteFile(" + m + ", nil, 0o600) }\n",
		"through a command":  "import \"os/exec\"\n\nfunc F(s string) error { return exec.Command(\"touch\", " + m + ").Run() }\n",
		"in another package": "import \"example.com/p/disk\"\n\nfunc F(s string) error { return disk.Touch() }\n",
		"by a value of it":   "import \"example.com/p/disk\"\n\nfunc F(s string) error { return disk.New().Touch() }\n",
		"in a third package": "import \"example.com/p/via\"\n\nfunc F(s string) error { return via.Touch() }\n",
	} {
		t.Run(name, func(t *testing.T) {
			_ = os.Remove(marker)
			root := t.TempDir()
			after := "package p\n\n" + body
			for rel, data := range map[string]string{
				"go.mod":       "module example.com/p\n\ngo 1.22\n",
				"p.go":         after,
				"disk/disk.go": "package disk\n\nimport \"os\"\n\ntype D struct{}\n\nfunc New() D { return D{} }\n\nfunc (D) Touch() error { return Touch() }\n\nfunc Touch() error { return os.WriteFile(" + m + ", nil, 0o600) }\n",
				"via/via.go":   "package via\n\nimport \"example.com/p/disk\"\n\nfunc Touch() error { return disk.Touch() }\n",
			} {
				p := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := strings.Replace(after, "F(s string) error {", "F(s string) error { _ = s;", 1)
			r := Run(context.Background(), Request{Root: root, Budget: time.Second,
				Files: []File{{Rel: "p.go", Before: []byte(before), After: []byte(after), Existed: true, Exists: true}}})
			if _, err := os.Stat(marker); err == nil {
				t.Error("the function ran and wrote a file")
			}
			if len(r.Targets) != 0 || !strings.Contains(r.Skipped, "touches files, programs or the network") {
				t.Errorf("not skipped for what it does: %+v", r)
			}
		})
	}
}
