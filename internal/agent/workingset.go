package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/repomap"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/treesitter"
)

// The working set is what compaction puts back besides the summary: the
// files the model had read in full and had not changed since, so the next
// step does not spend a round trip (and a tool result) re-reading each one.
// JANETCODE_OFF=workingset turns it off.
//
// Content is read from disk at compaction time rather than lifted from the
// old tool result. The result may have been pruned to a stub already, may
// carry an archive note, and goes stale if anything outside the agent (a
// formatter, a build step, the user) touched the file; the disk is what a
// re-read would return, so putting it back is exactly the read it saves.
const (
	workingSetFiles   = 8      // files put back whole
	workingSetTokens  = 12_000 // token budget for those, newest first
	workingSetStubs   = 6      // further files named with size and outline
	workingSetOutline = 40     // symbols listed per stub
)

type workingSetEntry struct {
	path, text string
}

// workingSetNote renders the section and returns the paths it covers, so
// touchedNote does not list them a second time. head is the part being
// summarised; tail stays verbatim after it, and a file the tail reads or
// changes is left out (it is already in view, or no longer what was read).
func (a *Agent) workingSetNote(head, tail []llm.Message) (string, map[string]bool) {
	if a.Off["workingset"] {
		return "", nil
	}
	root := a.RootDir()
	if root == "" {
		if h := a.HookRunner(); h != nil {
			root = h.Cwd
		}
	}
	if root == "" {
		return "", nil
	}
	errored := map[string]bool{}
	for _, m := range append(append([]llm.Message(nil), head...), tail...) {
		for _, b := range m.Blocks {
			if b.Type == llm.BlockToolResult && b.IsError {
				errored[b.ToolUseID] = true
			}
		}
	}
	type seen struct {
		order int
		ok    bool
	}
	last := map[string]seen{}
	n := 0
	for mi, m := range append(append([]llm.Message(nil), head...), tail...) {
		inTail := mi >= len(head)
		for _, b := range m.Blocks {
			if b.Type != llm.BlockToolUse {
				continue
			}
			p := pathArg(b.Input)
			if p == "" {
				continue
			}
			n++
			switch b.Name {
			case "read_file":
				var in struct{ Offset, Limit int }
				json.Unmarshal(b.Input, &in)
				whole := in.Offset == 0 && in.Limit == 0 && !errored[b.ID] && !errored[b.WireID()]
				last[p] = seen{order: n, ok: whole && !inTail}
			case "write_file", "edit_file", "notebook_edit", "ast_edit", "apply_patch", "rename_symbol":
				last[p] = seen{order: n}
			}
		}
	}
	var paths []string
	for p, s := range last {
		if s.ok {
			paths = append(paths, p)
		}
	}
	// Newest read first; the path breaks ties so the output is stable.
	sortPaths(paths, func(p string) int { return last[p].order })

	var full, stubs []workingSetEntry
	used := 0
	for _, p := range paths {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, p)
		}
		if rel, err := filepath.Rel(root, abs); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue // outside the project
		}
		data, err := os.ReadFile(abs)
		if err != nil || len(data) == 0 || !isText(data) {
			continue
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		var sb strings.Builder
		for i, l := range lines {
			fmt.Fprintf(&sb, "%d\t%s\n", i+1, l)
		}
		body := sb.String()
		if toks := estimateTokens(body); len(full) < workingSetFiles && used+toks <= workingSetTokens {
			full = append(full, workingSetEntry{p, tool.EscapeDelimiters(body)})
			used += toks
		} else if len(stubs) < workingSetStubs {
			stubs = append(stubs, workingSetEntry{p, fileStub(p, data, len(lines))})
		}
	}
	if len(full)+len(stubs) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("\n\nFiles you had read and have not changed since, as they are on disk now (numbered lines; no need to read them again):")
	covered := map[string]bool{}
	for _, e := range full {
		fmt.Fprintf(&b, "\n\n--- %s ---\n%s", e.path, strings.TrimRight(e.text, "\n"))
		covered[e.path] = true
	}
	for _, e := range stubs {
		fmt.Fprintf(&b, "\n\n--- %s (not included) ---\n%s", e.path, e.text)
		covered[e.path] = true
	}
	return b.String(), covered
}

// fileStub says how big a file too large for the budget is and, when a
// grammar knows the language, where its top-level definitions are, so a
// targeted read_file with offset/limit can take just the part needed.
func fileStub(path string, data []byte, lines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d lines, %d bytes; too large to repeat here, read the part you need with offset/limit.", lines, len(data))
	defs := repomap.Defs(path, data, treesitter.Parser())
	if len(defs) > workingSetOutline {
		defs = defs[:workingSetOutline]
	}
	if len(defs) > 0 {
		b.WriteString("\nOutline:")
		for _, d := range defs {
			fmt.Fprintf(&b, "\n%d\t%s %s", d.Line, d.Kind, d.Name)
		}
	}
	return b.String()
}

func isText(data []byte) bool {
	if len(data) > 512 {
		data = data[:512]
	}
	return !strings.ContainsRune(string(data), 0)
}

// sortPaths orders paths by key, highest first, then by name.
func sortPaths(paths []string, key func(string) int) {
	for i := 1; i < len(paths); i++ {
		for j := i; j > 0; j-- {
			a, b := paths[j-1], paths[j]
			if key(a) > key(b) || (key(a) == key(b) && a < b) {
				break
			}
			paths[j-1], paths[j] = b, a
		}
	}
}
