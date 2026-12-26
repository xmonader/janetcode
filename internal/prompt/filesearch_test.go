package prompt

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeTree(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// completeReady is CompletePath once the tree has been listed.
func completeReady(t *testing.T, root, partial string) []string {
	t.Helper()
	CompletePath(root, partial)
	if ready := Indexing(root); ready != nil {
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
			t.Fatal("the file list never arrived")
		}
	}
	return CompletePath(root, partial)
}

func TestCompletePathFindsFilesAnywhere(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "web/src/ButtonGroup.tsx", "internal/prompt/mentions.go", "mentions.md",
		".github/workflows/ci.yml", "node_modules/pkg/mentions.js", ".git/mentions", "secret/mentions.key")
	if err := os.WriteFile(filepath.Join(root, ".janetcodeignore"), []byte("secret/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for partial, want := range map[string]string{
		"btngrp":   "web/src/ButtonGroup.tsx", // letters in order
		"ttongro":  "web/src/ButtonGroup.tsx", // part of a name
		"src/butt": "web/src/ButtonGroup.tsx", // part of a path
		// The entry of this directory leads; .git, node_modules and
		// ignored files are not offered.
		"mentions": "mentions.md,internal/prompt/mentions.go",
		".github/": ".github/workflows/",
		"ci.yml":   "", // hidden until asked for
		// The directory's own prefix matches come first.
		".git":     ".git/,.github/,.github/workflows/,.github/workflows/ci.yml",
		"./btngrp": "",
	} {
		got := strings.Join(completeReady(t, root, partial), ",")
		if got != want {
			t.Errorf("%q: got %q, want %q", partial, got, want)
		}
	}
	// A bare @ and a directory listing stay as they were.
	if got := completeReady(t, root, "web/"); strings.Join(got, ",") != "web/src/" {
		t.Errorf("listing = %v", got)
	}
}

func TestFileSearchIsBounded(t *testing.T) {
	root := t.TempDir()
	for i := range 3 * fuzzyLimit {
		writeTree(t, root, "d/file"+strconv.Itoa(i))
	}
	if got := completeReady(t, root, "fil"); len(got) != fuzzyLimit {
		t.Errorf("%d results, want %d", len(got), fuzzyLimit)
	}
	writeTree(t, root, "d/e/deep")
	got := walkFiles(root, 2, time.Now().Add(time.Minute))
	if len(got) != 2 || got[0].path != "d/" {
		t.Errorf("capped walk = %v", got)
	}
}

// The list follows /cd, and a walk never runs in the caller.
func TestFileSearchFollowsTheDirectory(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	writeTree(t, one, "a/first.go")
	writeTree(t, two, "a/second.go")
	if got := completeReady(t, one, "first"); !slices.Equal(got, []string{"a/first.go"}) {
		t.Fatalf("got %v", got)
	}
	if got := completeReady(t, two, "first"); got != nil {
		t.Fatalf("the old directory's files were offered: %v", got)
	}
	if got := completeReady(t, two, "second"); !slices.Equal(got, []string{"a/second.go"}) {
		t.Fatalf("got %v", got)
	}
}
