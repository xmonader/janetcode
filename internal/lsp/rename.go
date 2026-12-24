package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Renaming asks the server for the edits and works out each file's new
// text in memory; writing them is the caller's, behind the same gates as
// any edit. Every edit is computed against exactly the bytes it is applied
// to: a server that was given a target's text only after it answered is
// asked again.

// RenameFile is one file a rename changes.
type RenameFile struct {
	Path          string // absolute
	Before, After []byte
	Edits         int
}

// RenamePlan is what a rename would do. Nothing has been written.
type RenamePlan struct {
	OldName string
	Line    int // 1-based, where the symbol was taken from
	Files   []RenameFile
}

type textEdit struct {
	Range   lspRange `json:"range"`
	NewText string   `json:"newText"`
}

// fileEdits is one document's part of a WorkspaceEdit.
type fileEdits struct {
	path    string
	version *int
	edits   []textEdit
}

// renameRounds bounds how often the server is asked again because a file
// it wants to change was not yet open with its current text.
const renameRounds = 4

// Rename works out the renaming of the symbol at pos to newName. There is
// no text-replacement fallback: a server that cannot do it is an error.
func (m *Manager) Rename(ctx context.Context, path string, pos Point, newName string) (*RenamePlan, error) {
	if !m.Enabled() || m.ServerFor(path) == "" {
		return nil, fmt.Errorf("no language server handles %s (%s)", path, strings.Join(m.Status(), "; "))
	}
	c, err := m.clientFor(ctx, path)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("the language server for %s is not available (%s)", path, strings.Join(m.Status(), "; "))
	}
	if !c.canRename {
		return nil, fmt.Errorf("the %s language server does not support rename", m.ServerFor(path))
	}
	// Shell commands change files behind the server's back.
	m.SyncFromDisk(ctx)
	c.resync(ctx)
	abs := m.abs(path)
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	if err := c.sync(ctx, abs, string(data)); err != nil {
		return nil, err
	}
	line, col, err := identPosition(strings.Split(string(data), "\n"), pos)
	if err != nil {
		return nil, err
	}
	m.warm(ctx, path)
	at := map[string]any{
		"textDocument": map[string]any{"uri": toURI(abs)},
		"position":     map[string]any{"line": line, "character": col},
	}
	if c.canPrepare {
		raw, err := m.askRename(ctx, c, "textDocument/prepareRename", at)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return nil, fmt.Errorf("the language server has nothing to rename for %q at %s:%d", pos.Symbol, m.rel(abs), line+1)
		}
	}
	params := map[string]any{"textDocument": at["textDocument"], "position": at["position"], "newName": newName}
	for round := 0; round < renameRounds; round++ {
		raw, err := m.askRename(ctx, c, "textDocument/rename", params)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			break
		}
		files, err := decodeWorkspaceEdit(raw)
		if err != nil {
			return nil, err
		}
		plan := &RenamePlan{OldName: pos.Symbol, Line: line + 1}
		stale := false
		for _, f := range files {
			before, err := os.ReadFile(f.path)
			if err != nil {
				return nil, fmt.Errorf("the rename changes %s, which cannot be read: %w", m.rel(f.path), err)
			}
			uri := toURI(f.path)
			c.docM.Lock()
			version, open := c.docs[uri]
			current := open && c.synced[uri] == sha256.Sum256(before)
			c.docM.Unlock()
			if !current {
				if err := c.sync(ctx, f.path, string(before)); err != nil {
					return nil, err
				}
				stale = true
				continue
			}
			if f.version != nil && *f.version != version {
				stale = true
				continue
			}
			after, n, err := applyTextEdits(before, f.edits)
			if err != nil {
				return nil, fmt.Errorf("the server's edit for %s was refused: %w", m.rel(f.path), err)
			}
			if string(after) != string(before) {
				plan.Files = append(plan.Files, RenameFile{Path: f.path, Before: before, After: after, Edits: n})
			}
		}
		if stale {
			continue
		}
		if len(plan.Files) == 0 {
			break
		}
		return plan, nil
	}
	return nil, fmt.Errorf("the language server returned no edits for renaming %q to %q", pos.Symbol, newName)
}

// RenameEach is Rename in plain values, handing each changed file to add:
// it satisfies tool.Renamer, which keeps this package out of the agent's
// dependencies.
func (m *Manager) RenameEach(ctx context.Context, path, symbol string, line int, newName string, add func(path string, before, after []byte, edits int)) error {
	plan, err := m.Rename(ctx, path, Point{Symbol: symbol, Line: line}, newName)
	if err != nil {
		return err
	}
	for _, f := range plan.Files {
		add(f.Path, f.Before, f.After, f.Edits)
	}
	return nil
}

// askRename sends one request, asking again while the server answers
// nothing or says to (it may still be indexing). A null answer that stays
// is nil, nil.
func (m *Manager) askRename(ctx context.Context, c *client, method string, params any) (json.RawMessage, error) {
	deadline := time.Now().Add(m.queryTimeout())
	wait := 250 * time.Millisecond
	for attempt := 0; ; attempt++ {
		qctx, cancel := context.WithDeadline(ctx, deadline)
		raw, err := c.call(qctx, method, params)
		cancel()
		loading := stillLoading(err)
		if err != nil && !transient(err) && !loading {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("the language server did not answer %s in time; try again", method)
			}
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		if err == nil && len(raw) > 0 && string(raw) != "null" {
			return raw, nil
		}
		// A crate takes longer to load than an empty answer is worth
		// waiting out, so that one is asked again until the deadline.
		if attempt >= maxEmptyRetries && !loading || time.Now().Add(wait).After(deadline) {
			if loading {
				return nil, fmt.Errorf("%s: %w", method, err)
			}
			return nil, nil
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		wait = min(wait*2, time.Second)
	}
}

// stillLoading reports rust-analyzer's answer for a position in a crate it
// has not loaded yet. It says the same of a position with no name on it,
// which then costs the whole timeout.
func stillLoading(err error) bool {
	var re *rpcError
	return errors.As(err, &re) && strings.Contains(re.Message, "No references found at position")
}

// resync brings every open document up to date with the disk and closes
// those whose file is gone.
func (c *client) resync(ctx context.Context) {
	for _, f := range c.openFiles() {
		data, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			uri := toURI(f)
			c.docM.Lock()
			delete(c.docs, uri)
			delete(c.synced, uri)
			delete(c.diags, uri)
			c.docM.Unlock()
			_ = c.notifyCtx(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}})
			continue
		}
		if err != nil {
			continue
		}
		if c.sync(ctx, f, string(data)) != nil {
			return
		}
	}
}

// Written tells the running servers that paths were rewritten, before any
// of them is diagnosed: one file checked while another is still the old
// text reports errors that are not there.
func (m *Manager) Written(ctx context.Context, paths ...string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	clients := make([]*client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.mu.Unlock()
	evs := make([]FileEvent, len(paths))
	for i, p := range paths {
		evs[i] = FileEvent{m.abs(p), Changed}
	}
	for _, c := range clients {
		if c.usable() {
			c.resync(ctx)
		}
	}
	m.NotifyChanged(evs...)
}

// identPosition is the protocol position of pos.Symbol: on pos.Line when
// given, else at its declaration, else its first use outside a comment.
func identPosition(lines []string, pos Point) (int, int, error) {
	name := pos.Symbol
	if name == "" {
		return 0, 0, errors.New("name the symbol to rename")
	}
	if pos.Line > len(lines) {
		return 0, 0, fmt.Errorf("line %d is past the end of the file (%d lines)", pos.Line, len(lines))
	}
	best, bestRank := [2]int{}, -1
	for i, l := range lines {
		if pos.Line > 0 && i != pos.Line-1 {
			continue
		}
		for from := 0; ; {
			j := strings.Index(l[from:], name)
			if j < 0 {
				break
			}
			at := from + j
			from = at + len(name)
			before, _ := utf8.DecodeLastRuneInString(l[:at])
			after, _ := utf8.DecodeRuneInString(l[at+len(name):])
			if identRune(before) || identRune(after) {
				continue
			}
			rank := 1
			if inComment(l, at) || inString(l[:at]) {
				rank = 0
			} else if declRe.MatchString(l[:at]) {
				rank = 2
			}
			if rank > bestRank {
				best, bestRank = [2]int{i, at}, rank
			}
		}
		if bestRank == 2 {
			break
		}
	}
	if bestRank < 0 {
		if pos.Line > 0 {
			return 0, 0, fmt.Errorf("%q does not appear on line %d", name, pos.Line)
		}
		return 0, 0, fmt.Errorf("%q does not appear in the file", name)
	}
	return best[0], utf16Col(lines[best[0]], best[1]), nil
}

func identRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

var quotedRe = regexp.MustCompile(`"(\\.|[^"\\])*"`)

// inString reports whether a double-quoted string is open at the end of
// prefix. It only ranks candidates, so it need not know every language.
func inString(prefix string) bool {
	return strings.Contains(quotedRe.ReplaceAllString(prefix, ""), `"`)
}

// decodeWorkspaceEdit reads a WorkspaceEdit. documentChanges wins over
// changes, as the protocol says, and anything but text edits is refused.
func decodeWorkspaceEdit(raw json.RawMessage) ([]fileEdits, error) {
	var w struct {
		Changes         map[string][]textEdit `json:"changes"`
		DocumentChanges []struct {
			Kind         string `json:"kind"`
			TextDocument struct {
				URI     string `json:"uri"`
				Version *int   `json:"version"`
			} `json:"textDocument"`
			Edits []textEdit `json:"edits"`
		} `json:"documentChanges"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("the server's rename answer could not be read: %w", err)
	}
	var out []fileEdits
	seen := map[string]bool{}
	add := func(uri string, version *int, edits []textEdit) error {
		if !strings.HasPrefix(uri, "file://") {
			return fmt.Errorf("the rename changes %q, which is not a file", uri)
		}
		p := filepath.Clean(fromURI(uri))
		key := p
		if real, err := filepath.EvalSymlinks(p); err == nil {
			key = real
		}
		if seen[key] {
			return fmt.Errorf("the server listed %s twice; refused", p)
		}
		seen[key] = true
		out = append(out, fileEdits{p, version, edits})
		return nil
	}
	if w.DocumentChanges != nil {
		for _, d := range w.DocumentChanges {
			if d.Kind != "" {
				return nil, fmt.Errorf("this rename would also %s a file, which is not supported; nothing was changed", d.Kind)
			}
			if err := add(d.TextDocument.URI, d.TextDocument.Version, d.Edits); err != nil {
				return nil, err
			}
		}
	} else {
		for uri, edits := range w.Changes {
			if err := add(uri, nil, edits); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

// applyTextEdits applies edits to data, whose positions count lines and
// UTF-16 units. An edit that does not fit, or overlaps another, fails the
// whole file.
func applyTextEdits(data []byte, edits []textEdit) ([]byte, int, error) {
	if !utf8.Valid(data) {
		return nil, 0, errors.New("the file is not UTF-8")
	}
	// starts[i] is where line i begins, ends[i] where its text stops.
	starts, ends := []int{0}, []int{}
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\r':
			ends = append(ends, i)
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		case '\n':
			ends = append(ends, i)
			starts = append(starts, i+1)
		}
	}
	ends = append(ends, len(data))
	offset := func(p lspPosition) (int, error) {
		if p.Line < 0 || p.Line >= len(starts) || p.Character < 0 {
			return 0, fmt.Errorf("position %d:%d is outside the file", p.Line+1, p.Character+1)
		}
		at, units := starts[p.Line], 0
		for units < p.Character && at < ends[p.Line] {
			r, n := utf8.DecodeRune(data[at:])
			units += utf16.RuneLen(r)
			at += n
		}
		if units != p.Character {
			return 0, fmt.Errorf("position %d:%d is not in the line", p.Line+1, p.Character+1)
		}
		return at, nil
	}
	type span struct {
		from, to int
		text     string
	}
	spans := make([]span, 0, len(edits))
	for _, e := range edits {
		from, err := offset(e.Range.Start)
		if err != nil {
			return nil, 0, err
		}
		to, err := offset(e.Range.End)
		if err != nil {
			return nil, 0, err
		}
		if to < from {
			return nil, 0, errors.New("an edit ends before it starts")
		}
		spans = append(spans, span{from, to, e.NewText})
	}
	sort.SliceStable(spans, func(i, j int) bool {
		return spans[i].from < spans[j].from || spans[i].from == spans[j].from && spans[i].to < spans[j].to
	})
	var out []byte
	done, n := 0, 0
	for i, s := range spans {
		// The same replacement twice is one edit; insertions at one point
		// are applied in the order given.
		if i > 0 && s == spans[i-1] && s.to > s.from {
			continue
		}
		if s.from < done {
			return nil, 0, errors.New("its edits overlap")
		}
		out = append(append(out, data[done:s.from]...), s.text...)
		done = s.to
		n++
	}
	return append(out, data[done:]...), n, nil
}
