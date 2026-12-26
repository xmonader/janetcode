package team

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// maxFiles bounds how many team files one directory is read for.
const maxFiles = 64

// File is a team file as found.
type File struct {
	Name   string
	Path   string
	Source string // "user" or "project"
	Spec   Spec
	// Err is why the file cannot be used.
	Err error
}

// Load reads every team visible: teams/ under the config directory, then
// .janetcode/teams/ in the project, whose teams shadow the user's of the
// same name. projectDir is "" when the project is not trusted for them.
func Load(projectDir, configDir string) []File {
	byName := map[string]File{}
	type loc struct{ dir, source string }
	var locs []loc
	if configDir != "" {
		locs = append(locs, loc{filepath.Join(configDir, "teams"), "user"})
	}
	if projectDir != "" {
		locs = append(locs, loc{filepath.Join(projectDir, ".janetcode", "teams"), "project"})
	}
	for _, l := range locs {
		entries, err := os.ReadDir(l.dir)
		if err != nil {
			continue
		}
		n := 0
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".md")
			if !ok || e.IsDir() || strings.EqualFold(name, "README") || n >= maxFiles {
				continue
			}
			n++
			f := File{Name: name, Path: filepath.Join(l.dir, e.Name()), Source: l.source}
			var data []byte
			if data, f.Err = read(f.Path); f.Err == nil {
				f.Spec, f.Err = Parse(name, string(data))
			}
			byName[strings.ToLower(name)] = f
		}
	}
	out := make([]File, 0, len(byName))
	for _, f := range byName {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func read(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// One byte over, so that Parse says the file is too large.
	return io.ReadAll(io.LimitReader(f, maxFileBytes+1))
}

// Save writes spec as teams/<name>.md under the config directory and
// returns the path. It does not write over a file unless force is set.
func Save(configDir, name string, spec Spec, force bool) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("a team's name is letters, digits, - and _, not %q", name)
	}
	if configDir == "" {
		return "", errors.New("there is no config directory to save in")
	}
	spec.Name = name
	text, err := spec.Render()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(configDir, "teams")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name+".md")
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		// Removed first, so that a link there is replaced and not followed.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%s exists; add force to replace it", path)
	}
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return path, err
}
