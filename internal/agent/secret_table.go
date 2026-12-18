package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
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
