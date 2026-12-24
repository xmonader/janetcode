package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// Conditional instructions. Anything in the system prompt is paid for on
// every request of every session, so what is worth saying about one
// corner of a repository usually goes unsaid. A path-scoped rule is sent
// only when a tool call touches a path it names, and then once for the
// session — the one way to add instructions without adding to the
// prefix. The text arrives as harness text before the next model call,
// not appended to a tool result, so a rule reads as something the
// session was told rather than as output from the tool.

// touchedPaths is what a call is about, as far as a rule is concerned:
// the paths a file tool declares it will write, plus any path named in
// the input. A command's text is not a path and is not matched, so a
// rule cannot be brought in by a word in a shell line.
func touchedPaths(t tool.Tool, input json.RawMessage) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if tc, ok := t.(tool.Toucher); ok {
		if paths, err := tc.Touches(input); err == nil {
			for _, p := range paths {
				add(p)
			}
		}
	}
	var in map[string]any
	if json.Unmarshal(input, &in) == nil {
		if s, ok := in["path"].(string); ok {
			add(s)
		}
		if list, ok := in["paths"].([]any); ok {
			for _, v := range list {
				if s, ok := v.(string); ok {
					add(s)
				}
			}
		}
		if edits, ok := in["edits"].([]any); ok {
			for _, e := range edits {
				if m, ok := e.(map[string]any); ok {
					if s, ok := m["path"].(string); ok {
						add(s)
					}
				}
			}
		}
	}
	return out
}

// projectRelative adds, for every absolute path inside root, the same
// path relative to root. Rules and skills name project-relative globs
// ("db/migrations/*.sql"), while a model often passes the absolute path
// and the file tools' Touches always resolve to one; matched as it was,
// such a call never brought its rule in. A path outside root is left as
// it is. An empty root is the process working directory.
func projectRelative(paths []string, root string) []string {
	if root == "" {
		root, _ = os.Getwd()
	}
	if root == "" {
		return paths
	}
	roots := []string{filepath.Clean(root)}
	if r, err := filepath.EvalSymlinks(root); err == nil && r != roots[0] {
		roots = append(roots, r)
	}
	out := paths
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			continue
		}
		for _, r := range roots {
			rel, err := filepath.Rel(r, p)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			if !slices.Contains(out, rel) {
				out = append(out, rel)
			}
			break
		}
	}
	return out
}

// applyPathRules asks for what a call's paths bring in (a subdirectory's
// instruction file, scoped rules, scoped skills) and queues it for the
// next model call.
func (a *Agent) applyPathRules(t tool.Tool, input json.RawMessage, emit func(Event)) {
	paths := projectRelative(touchedPaths(t, input), a.RootDir())
	if len(paths) == 0 {
		return
	}
	a.retainInjected()
	instructions := a.PathInstructions
	if a.Off["subinstructions"] {
		instructions = nil
	}
	for n, ask := range []func([]string) []string{instructions, a.PathRules, a.PathSkills} {
		if ask == nil {
			continue
		}
		for _, text := range ask(paths) {
			// A resumed session can hold a text its injector has not
			// sent. A skill is left to its own notion of fresh.
			if strings.TrimSpace(text) == "" || n < 2 && a.holds(text) {
				continue
			}
			a.queueHarness(text)
			emit(Event{Kind: EvNotice, Text: textfmt.FirstLine(text, 70)})
		}
	}
}
