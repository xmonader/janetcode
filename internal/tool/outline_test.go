package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// longGo is a Go file with funcs functions of body lines each.
func longGo(funcs, body int) string {
	var b strings.Builder
	b.WriteString("package long\n\nimport \"fmt\"\n\n")
	for i := 0; i < funcs; i++ {
		fmt.Fprintf(&b, "func F%d() {\n", i)
		for j := 0; j < body; j++ {
			fmt.Fprintf(&b, "\tfmt.Println(\"function %d says line number %d\")\n", i, j)
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

func outlineRead(t *testing.T, rf ReadFile, ctx context.Context, args map[string]any) string {
	t.Helper()
	req, _ := json.Marshal(args)
	out, err := rf.Run(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeAt(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOutlineTriggers(t *testing.T) {
	on := WithOutline(context.Background())
	for _, c := range []struct {
		name, file, content string
		ctx                 context.Context
		args                map[string]any
		want                bool
	}{
		{"long source", "a.go", longGo(10, 50), on, nil, true},
		{"not asked for", "a.go", longGo(10, 50), context.Background(), nil, false},
		{"offset", "a.go", longGo(10, 50), on, map[string]any{"offset": 1}, false},
		{"limit", "a.go", longGo(10, 50), on, map[string]any{"limit": 2000}, false},
		{"anchors", "a.go", longGo(10, 50), on, map[string]any{"anchors": true}, false},
		{"under 400 lines", "a.go", longGo(5, 70), on, nil, false},
		{"under 3000 tokens", "a.py", strings.Repeat("def f():\n pass\n", 250), on, nil, false},
		{"four definitions", "a.go", longGo(4, 150), on, nil, false},
		{"outline too big", "a.go", longGo(1000, 0), on, nil, false},
		{"not source", "a.txt", longGo(10, 50), on, nil, false},
		{"go that does not parse", "a.go", longGo(10, 50) + "func (\nconst a = 1\nconst b = 2\nconst c = 3\nconst d = 4\nconst e = 5\n", on, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeAt(t, dir, c.file, c.content)
			args := map[string]any{"path": c.file}
			for k, v := range c.args {
				args[k] = v
			}
			out := outlineRead(t, ReadFile{Root: dir, Seen: &Seen{}}, c.ctx, args)
			if _, got := OutlinedLines(out); got != c.want {
				t.Fatalf("outlined = %v, want %v:\n%.600s", got, c.want, out)
			}
		})
	}
}

func TestOutlineThenText(t *testing.T) {
	dir := t.TempDir()
	content := longGo(10, 50)
	writeAt(t, dir, "a.go", content)
	rf := ReadFile{Root: dir, Seen: &Seen{}}
	ctx := WithOutline(context.Background())
	args := map[string]any{"path": "a.go"}

	out := outlineRead(t, rf, ctx, args)
	lines := strings.Count(content, "\n")
	if n, ok := OutlinedLines(out); !ok || n != lines {
		t.Fatalf("OutlinedLines = %d %v, want %d:\n%.400s", n, ok, lines, out)
	}
	for _, want := range []string{"1\tpackage long", "3\timport \"fmt\"", "\n5: func F0() {\n", "\n58: func F1() {\n", "limit: 2000"} {
		if !strings.Contains(out, want) {
			t.Errorf("outline lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "function 3 says line number 40") {
		t.Error("outline holds a body line")
	}
	full := outlineRead(t, rf, ctx, args)
	if !strings.Contains(full, "function 3 says line number 40") {
		t.Fatalf("second read is not the text:\n%.400s", full)
	}
	// A changed file is a new one.
	writeAt(t, dir, "a.go", content+"func Last() {}\n")
	if _, ok := OutlinedLines(outlineRead(t, rf, ctx, args)); !ok {
		t.Error("changed file not outlined")
	}
}

// An outline shows none of the body, so it must not count as a read.
func TestOutlineIsNotARead(t *testing.T) {
	dir := t.TempDir()
	p := writeAt(t, dir, "a.go", longGo(10, 50))
	seen := &Seen{}
	rf := ReadFile{Root: dir, Seen: seen}
	outlineRead(t, rf, WithOutline(context.Background()), map[string]any{"path": "a.go"})
	if seen.Read(p) || len(seen.Reads()) != 0 {
		t.Fatal("outline recorded the file as read")
	}
	if err := seen.CheckAt(context.Background(), nil, p, "a.go", "write"); err == nil {
		t.Error("write_file allowed after only an outline")
	}
	// As for an unread file, an edit names what it replaces and passes.
	if err := seen.CheckAt(context.Background(), nil, p, "a.go", "edit"); err != nil {
		t.Errorf("edit refused: %v", err)
	}
}

func TestOutlineNested(t *testing.T) {
	var b strings.Builder
	for c := 0; c < 4; c++ {
		fmt.Fprintf(&b, "class C%d:\n    def get(self):\n", c)
		b.WriteString(strings.Repeat("        print('a line of the body of get')\n", 120))
	}
	dir := t.TempDir()
	writeAt(t, dir, "a.py", b.String())
	out := outlineRead(t, ReadFile{Root: dir, Seen: &Seen{}}, WithOutline(context.Background()), map[string]any{"path": "a.py"})
	// Every method of the same name is listed, indented under its class.
	if n := strings.Count(out, ":   def get(self):"); n != 4 {
		t.Fatalf("%d methods listed, want 4:\n%s", n, out)
	}
}
