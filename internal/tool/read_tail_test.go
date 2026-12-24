package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileNegativeOffsetReadsFromTheEnd(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("a\nb\nc\nd\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rf := ReadFile{Root: root}
	for in, want := range map[string]string{
		`{"path":"f","offset":-2}`:           "4\td\n5\te\n",
		`{"path":"f","offset":-3,"limit":2}`: "3\tc\n4\td\n... (1 more lines)\n",
		`{"path":"f","offset":-5}`:           "1\ta\n2\tb\n3\tc\n4\td\n5\te\n",
		`{"path":"f","offset":-500}`:         "1\ta\n2\tb\n3\tc\n4\td\n5\te\n",
		`{"path":"f","offset":0,"limit":1}`:  "1\ta\n... (4 more lines)\n",
	} {
		got, err := rf.Run(context.Background(), []byte(in))
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", in, got, err, want)
		}
	}
	r, err := rf.RunRich(context.Background(), []byte(`{"path":"f","offset":-2}`))
	if err != nil || !strings.Contains(string(r.Data), `"offset":4`) {
		t.Errorf("data = %s, %v", r.Data, err)
	}
	if got := FromLine(-20); got != " from 20 lines before the end" {
		t.Errorf("header %q", got)
	}
}
