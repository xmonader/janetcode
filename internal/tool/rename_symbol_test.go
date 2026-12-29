package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xmonader/janetcode/internal/lsp"
)

// renameFixture is a tool over the fake language server, for *.foo files.
func renameFixture(t *testing.T, files map[string]string, serverArgs ...string) (RenameSymbol, string) {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, files)
	script, err := filepath.Abs("../lsp/testdata/fakels.py")
	if err != nil {
		t.Fatal(err)
	}
	m := lsp.New(root, lsp.Config{Timeout: 2, Servers: map[string]lsp.Server{
		"fake": {Command: append([]string{"python3", script}, serverArgs...), Extensions: []string{".foo"}},
	}})
	t.Cleanup(m.Close)
	return NewRenameSymbol(root, NewLocal(root), &Seen{}, &IOCache{}, m), root
}

func wantFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
}

const renameCall = `{"path":"a.foo","symbol":"old","new_name":"fresh"}`

var renameTree = map[string]string{
	"a.foo":     "def old\nprint \"é😀\", old\r\n",
	"sub/b.foo": "old() older\n",
}

var renamedTree = map[string]string{
	"a.foo":     "def fresh\nprint \"é😀\", fresh\r\n",
	"sub/b.foo": "fresh() older\n",
}

func TestRenameSymbolAcrossFiles(t *testing.T) {
	for _, mode := range []string{"--rename", "--changes"} {
		args := []string{"--rename"}
		if mode != "--rename" {
			args = append(args, mode)
		}
		rs, root := renameFixture(t, renameTree, args...)
		ctx := context.Background()
		in, err := rs.Plan(ctx, []byte(renameCall))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(in), `"planned_files":["a.foo","sub/b.foo"]`) {
			t.Fatalf("%s: planned = %s", mode, in)
		}
		wantFiles(t, root, renameTree)
		preview, err := rs.Preview(ctx, in)
		if err != nil || !strings.Contains(preview, "a.foo") || !strings.Contains(preview, "sub/b.foo") || !strings.Contains(preview, "+fresh() older") {
			t.Fatalf("%s: preview = %q %v", mode, preview, err)
		}
		// The call as the model sent it names its files too.
		if paths, err := rs.Touches([]byte(renameCall)); err != nil || len(paths) != 2 {
			t.Fatalf("touches = %q %v", paths, err)
		}
		out, err := rs.Run(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if out != "Renamed old to fresh: 3 edits in 2 files\na.foo: 2\nsub/b.foo: 1" {
			t.Errorf("%s: out = %q", mode, out)
		}
		wantFiles(t, root, renamedTree)
	}
}

// A file the server had open, then changed by a command, is renamed from
// what is on disk now.
func TestRenameSymbolUsesTheTextOnDisk(t *testing.T) {
	rs, root := renameFixture(t, renameTree, "--rename")
	ctx := context.Background()
	if _, err := rs.Plan(ctx, []byte(renameCall)); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{"sub/b.foo": "# moved down\nold()\n"})
	in, err := rs.Plan(ctx, []byte(renameCall))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Run(ctx, in); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, root, map[string]string{"sub/b.foo": "# moved down\nfresh()\n"})
}

func TestRenameSymbolRunsOnlyWhatWasPlanned(t *testing.T) {
	ctx := context.Background()
	for name, breakIt := range map[string]func(rs RenameSymbol, root string, in []byte) []byte{
		"a file changed after planning": func(_ RenameSymbol, root string, in []byte) []byte {
			os.WriteFile(filepath.Join(root, "sub/b.foo"), []byte("old() changed\n"), 0o644)
			return in
		},
		"the new name was rewritten": func(_ RenameSymbol, _ string, in []byte) []byte {
			return []byte(strings.Replace(string(in), `"fresh"`, `"other"`, 1))
		},
		"the file list was rewritten": func(_ RenameSymbol, _ string, in []byte) []byte {
			return []byte(strings.Replace(string(in), `,"sub/b.foo"`, ``, 1))
		},
		"a file read earlier changed": func(rs RenameSymbol, root string, in []byte) []byte {
			rs.Seen.Record(filepath.Join(root, "sub/b.foo"), []byte("what was read\n"))
			return in
		},
		"never planned": func(RenameSymbol, string, []byte) []byte {
			return []byte(`{"path":"a.foo","symbol":"old","new_name":"z","planned_files":["a.foo"]}`)
		},
	} {
		rs, root := renameFixture(t, renameTree, "--rename")
		in, err := rs.Plan(ctx, []byte(renameCall))
		if err != nil {
			t.Fatal(err)
		}
		in = breakIt(rs, root, in)
		if _, err := rs.Run(ctx, in); err == nil || !ChangedNothing(err) {
			t.Errorf("%s: err = %v", name, err)
		}
		wantFiles(t, root, map[string]string{"a.foo": renameTree["a.foo"]})
	}
}

func TestRenameSymbolRefusals(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"x.foo": "old\n"})
	slashed := filepath.ToSlash(outside)
	if slashed[0] != '/' { // C:/x is /C:/x in a URI
		slashed = "/" + slashed
	}
	one := `{"range":{"start":{"line":0,"character":4},"end":{"line":0,"character":7}},"newText":"fresh"}`
	mine := `"ROOT/a.foo":[` + one + `]`
	theirs := `[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"fresh"}]`
	for name, c := range map[string]struct{ reply, want string }{
		"outside the workspace": {`{"changes":{` + mine + `,"file://` + slashed + `/x.foo":` + theirs + `}}`, "outside"},
		"through a link":        {`{"changes":{` + mine + `,"ROOT/link/x.foo":` + theirs + `}}`, "outside"},
		"a file operation":      {`{"documentChanges":[{"textDocument":{"uri":"ROOT/a.foo"},"edits":[` + one + `]},{"kind":"rename","oldUri":"ROOT/a.foo","newUri":"ROOT/c.foo"}]}`, "rename a file"},
		"overlapping edits":     {`{"changes":{"ROOT/a.foo":[` + one + `,{"range":{"start":{"line":0,"character":5},"end":{"line":0,"character":6}},"newText":"q"}]}}`, "overlap"},
		"no edits":              {`{"changes":{}}`, "no edits"},
		"a null answer":         {`null`, "no edits"},
		"a stale version":       {`{"documentChanges":[{"textDocument":{"uri":"ROOT/a.foo","version":99},"edits":[` + one + `]}]}`, "no edits"},
	} {
		replyFile := filepath.Join(t.TempDir(), "reply.json")
		os.WriteFile(replyFile, []byte(c.reply), 0o644)
		rs, root := renameFixture(t, renameTree, "--rename-reply="+replyFile)
		if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		if _, err := rs.Plan(context.Background(), []byte(renameCall)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
		wantFiles(t, root, renameTree)
		wantFiles(t, outside, map[string]string{"x.foo": "old\n"})
	}
}

func TestRenameSymbolSaysWhyItCannot(t *testing.T) {
	ctx := context.Background()
	rs, _ := renameFixture(t, renameTree, "--rename")
	for in, want := range map[string]string{
		`{"path":"a.foo","symbol":"old","new_name":"conflict"}`:     "renaming would conflict",
		`{"path":"a.foo","symbol":"absent","new_name":"x"}`:         "does not appear",
		`{"path":"a.foo","symbol":"old","new_name":"old"}`:          "not a different name",
		`{"path":"a.txt","symbol":"old","new_name":"x"}`:            "no language server handles",
		`{"path":"../x.foo","symbol":"old","new_name":"x"}`:         "outside",
		`{"path":"a.foo","symbol":"old","new_name":"x","column":1}`: "column",
	} {
		if _, err := rs.Plan(ctx, []byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", in, err, want)
		}
	}
	plain, _ := renameFixture(t, renameTree)
	if _, err := plain.Plan(ctx, []byte(renameCall)); err == nil || !strings.Contains(err.Error(), "does not support rename") {
		t.Errorf("no renameProvider: err = %v", err)
	}
}

func TestRenameSymbolRestoresOnAFailedWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a directory cannot be made read-only that way on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only directories")
	}
	rs, root := renameFixture(t, renameTree, "--rename")
	in, err := rs.Plan(context.Background(), []byte(renameCall))
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	os.Chmod(sub, 0o555)
	defer os.Chmod(sub, 0o755)
	if _, err := rs.Run(context.Background(), in); err == nil || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("err = %v", err)
	}
	wantFiles(t, root, renameTree)
}

func TestRenameSymbolGuardsItsOwnFiles(t *testing.T) {
	rs, _ := renameFixture(t, renameTree, "--rename")
	in, _ := json.Marshal(renameInput{Path: "a.foo", Symbol: "old", NewName: "x", Planned: []string{"a.foo", ".janetcode/config.json"}})
	if ask, _ := rs.Guard(in); !ask {
		t.Error("a rename into janetcode's own settings did not ask")
	}
}

// TestRenameSymbolGopls renames a function across two packages with the
// real server, and builds the result.
func TestRenameSymbolGopls(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"cfg/cfg.go": `package cfg

// Load reads the configuration.
func Load() string { return "Load" }
`,
		"cfg/use.go": `package cfg

var Default = Load()
`,
		"main.go": `package main

import "example.com/m/cfg"

func main() {
	// Load is mentioned here and stays.
	s := "é😀 Load"; _ = s; _ = cfg.Load()
}
`,
	})
	m := lsp.New(root, lsp.Config{Timeout: 60})
	defer m.Close()
	rs := NewRenameSymbol(root, NewLocal(root), &Seen{}, &IOCache{}, m)
	ctx := context.Background()
	// Named at a use in another package.
	in, err := rs.Plan(ctx, []byte(`{"path":"main.go","symbol":"Load","line":7,"new_name":"Read"}`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := rs.Run(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "in 3 files") {
		t.Errorf("out = %q", out)
	}
	wantFiles(t, root, map[string]string{
		"cfg/cfg.go": `package cfg

// Read reads the configuration.
func Read() string { return "Load" }
`,
		"cfg/use.go": `package cfg

var Default = Read()
`,
		"main.go": `package main

import "example.com/m/cfg"

func main() {
	// Load is mentioned here and stays.
	s := "é😀 Load"; _ = s; _ = cfg.Read()
}
`,
	})
	build := exec.Command("go", "build", "./...")
	build.Dir = root
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	// Nothing is stale for the server after its own rename.
	for _, f := range []string{"cfg/cfg.go", "cfg/use.go", "main.go"} {
		if lines, _, err := m.Diagnose(ctx, f); err != nil || len(lines) != 0 {
			t.Errorf("%s diagnostics = %q %v", f, lines, err)
		}
	}
}

func TestRenameSymbolRustAnalyzer(t *testing.T) {
	if _, err := exec.LookPath("rust-analyzer"); err != nil {
		t.Skip("rust-analyzer not installed")
	}
	if err := exec.Command("rust-analyzer", "--version").Run(); err != nil {
		t.Skip("rust-analyzer does not run")
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"Cargo.toml":  "[package]\nname = \"m\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"src/cfg.rs":  "pub fn load() -> u8 {\n    1\n}\n",
		"src/main.rs": "mod cfg;\n\nfn main() {\n    let _s = \"é😀 load\"; let _n = cfg::load();\n}\n",
	})
	m := lsp.New(root, lsp.Config{Timeout: 60})
	defer m.Close()
	rs := NewRenameSymbol(root, NewLocal(root), &Seen{}, &IOCache{}, m)
	call := []byte(`{"path":"src/cfg.rs","symbol":"load","new_name":"read"}`)
	// A cold server: the first request is made while it is still loading.
	in, err := rs.Plan(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Run(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, root, map[string]string{
		"src/cfg.rs":  "pub fn read() -> u8 {\n    1\n}\n",
		"src/main.rs": "mod cfg;\n\nfn main() {\n    let _s = \"é😀 load\"; let _n = cfg::read();\n}\n",
	})
}
