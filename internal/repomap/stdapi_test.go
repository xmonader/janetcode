package repomap

import (
	"os"
	"path/filepath"
	"testing"
)

// A toolchain the go command downloaded has src and no api directory. The
// names come from the source then; commands and internal packages are not
// API.
func TestGoAPIFallsBackToTheSource(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"src/regexp/regexp.go": "package regexp\n\ntype Regexp struct {\n\tLongest bool\n}\n\nfunc MustCompile(s string) *Regexp { return nil }\n\nfunc (re *Regexp) ExpandString(dst []byte) []byte {\n\treturn re.expand(dst)\n}\n",
		"src/os/file.go":       "package os\n\nconst (\n\tO_RDONLY int = 0\n)\n\nvar ErrClosed = 1\n",
		"src/cmd/go/main.go":   "package main\n\nfunc OnlyInCmd() {}\n",
		"src/internal/x/x.go":  "package x\n\nfunc OnlyInternal() {}\n",
		"src/os/file_test.go":  "package os\n\nfunc TestOnly() {}\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := loadGoAPI(root)
	for _, want := range []string{"Regexp", "Longest", "MustCompile", "ExpandString", "O_RDONLY", "ErrClosed"} {
		if !names[want] {
			t.Errorf("%s is not known", want)
		}
	}
	for _, not := range []string{"OnlyInCmd", "OnlyInternal", "TestOnly", "expand"} {
		if names[not] {
			t.Errorf("%s is taken for standard-library API", not)
		}
	}
}
