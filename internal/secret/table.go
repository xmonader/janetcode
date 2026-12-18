package secret

import (
	"fmt"
	"regexp"
	"strconv"
	"sync"
)

// Table is the session's memory of what it redacted. A bare "[redacted]"
// tells the model a value is hidden but not which, so a model editing a
// file that holds a key copied the placeholder into its edit and wrote
// it over the key. Table numbers each distinct value ("[redacted:3]")
// and keeps the value, in memory only, so a file-writing tool can put
// the real one back where the model copied the placeholder — and refuse
// a placeholder that matches nothing, rather than write it to disk.
//
// The values are never written anywhere: no log, no session file, no
// transcript. The zero value is not usable; call NewTable.
type Table struct {
	mu    sync.Mutex
	byVal map[string]int
	vals  []string // vals[i] is the value of placeholder i+1
}

// NewTable returns an empty table.
func NewTable() *Table { return &Table{byVal: map[string]int{}} }

// placeholderRe matches the bare form and the numbered one.
var placeholderRe = regexp.MustCompile(`\[redacted(?::(\d+))?\]`)

func (t *Table) id(value string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n, ok := t.byVal[value]; ok {
		return n
	}
	t.vals = append(t.vals, value)
	t.byVal[value] = len(t.vals)
	return len(t.vals)
}

// Redact is the package's Redact with numbered placeholders: the same
// spans are found, and each is replaced by "[redacted:N]". The same
// value always gets the same N within a table.
func (t *Table) Redact(text string) (string, int) {
	out, n, _ := redactSecretsWith(text, func(v string) string {
		return fmt.Sprintf("[redacted:%d]", t.id(v))
	})
	return out, n
}

// Issued reports whether the table has redacted anything yet.
func (t *Table) Issued() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.vals) > 0
}

// Restore puts the real value back for every known numbered placeholder
// in text. It returns the placeholders it could not resolve: an id the
// table never issued, or the bare legacy form, which names no value.
func (t *Table) Restore(text string) (string, []string) {
	var unknown []string
	out := placeholderRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := placeholderRe.FindStringSubmatch(m)
		if sub[1] != "" {
			if i, err := strconv.Atoi(sub[1]); err == nil {
				t.mu.Lock()
				defer t.mu.Unlock()
				if i >= 1 && i <= len(t.vals) {
					return t.vals[i-1]
				}
			}
		}
		unknown = append(unknown, m)
		return m
	})
	return out, unknown
}
