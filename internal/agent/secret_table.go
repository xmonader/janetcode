package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/xmonader/janetcode/internal/secret"
)

// secretVault is the agent's table of redacted values, made on first use.
// It lives only in memory for the life of the agent.
type secretVault struct {
	once  sync.Once
	table *secret.Table
}

func (v *secretVault) get() *secret.Table {
	v.once.Do(func() { v.table = secret.NewTable() })
	return v.table
}

// secretWriters are the structured tools whose input becomes file content,
// and so the ones a copied placeholder would corrupt.
var secretWriters = map[string]bool{
	"edit_file": true, "write_file": true, "apply_patch": true,
	"notebook_edit": true, "ast_edit": true,
}

// restoreSecrets puts the real value back for every redaction placeholder
// the model copied into a file-writing tool's input, and refuses a call
// carrying one that names nothing. Bash is not covered: a heredoc is a
// command line, not structured input.
func (a *Agent) restoreSecrets(name string, input json.RawMessage) (json.RawMessage, error) {
	if a.Off["scrub"] || !secretWriters[name] || !bytes.Contains(input, []byte("[redacted")) {
		return input, nil
	}
	table := a.vault.get()
	var value any
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return input, nil
	}
	paths, olds := collectTargets(value)
	var unknown []string
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			out, bad := table.Restore(x)
			unknown = append(unknown, bad...)
			return out
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		}
		return v
	}
	value = walk(value)
	unknown = a.unexcused(name, unknown, paths, olds)
	if len(unknown) > 0 {
		return nil, fmt.Errorf("%s refused: the input contains %s, a placeholder for a value that was hidden from you and that this session cannot restore; writing it would put the literal placeholder in the file. Read the file again and leave those lines out of old_string/new_string, or ask the user to make the change", name, strings.Join(unknown, ", "))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return input, nil
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// collectTargets gathers, before restoring, the files an input names and
// the old_string text it matches against.
func collectTargets(v any) (paths, olds []string) {
	var walk func(k string, v any)
	walk = func(k string, v any) {
		switch x := v.(type) {
		case string:
			switch k {
			case "path", "file_path", "notebook_path":
				paths = append(paths, x)
			case "old_string":
				olds = append(olds, x)
			case "input", "patch":
				for _, l := range strings.Split(x, "\n") {
					for _, h := range []string{"*** Update File:", "*** Delete File:", "*** Move to:"} {
						if strings.HasPrefix(strings.TrimSpace(l), h) {
							paths = append(paths, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), h)))
						}
					}
				}
			}
		case []any:
			for _, e := range x {
				walk(k, e)
			}
		case map[string]any:
			for kk, e := range x {
				walk(kk, e)
			}
		}
	}
	walk("", v)
	return
}

// unexcused drops the placeholders that are legitimate text: ones the
// target file already contains verbatim (janetcode's own source is full
// of "[redacted]"), or, for edit_file, ones inside old_string itself.
func (a *Agent) unexcused(name string, unknown, paths, olds []string) []string {
	if len(unknown) == 0 {
		return nil
	}
	var disk []string
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.RootDir(), p)
		}
		if b, err := os.ReadFile(p); err == nil {
			disk = append(disk, string(b))
		}
	}
	if name == "edit_file" {
		disk = append(disk, olds...)
	}
	var left []string
	for _, m := range unknown {
		found := false
		for _, d := range disk {
			if strings.Contains(d, m) {
				found = true
				break
			}
		}
		if !found {
			left = append(left, m)
		}
	}
	return left
}
