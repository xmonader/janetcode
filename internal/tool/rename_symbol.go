package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/xmonader/janetcode/internal/diff"
)

// Renamer works out a rename across the project without writing it, handing
// each file it changes to add, and is told which files were then written.
// The language servers' manager is one.
type Renamer interface {
	RenameEach(ctx context.Context, path, symbol string, line int, newName string, add func(path string, before, after []byte, edits int)) error
	Written(ctx context.Context, paths ...string)
}

// RenameSymbol renames a symbol everywhere through the language server.
// Its arguments do not name the files it changes, so it is a Planner: the
// agent has it work them out first and put them in the input, where every
// gate that judges a write reads them (see perm.CallPaths). Run applies
// exactly that plan or nothing.
type RenameSymbol struct {
	Root  string
	WS    *Workspace
	Seen  *Seen
	Cache *IOCache
	LSP   Renamer
	plans *renamePlans
}

// NewRenameSymbol builds the tool; copies of it share their plans.
func NewRenameSymbol(root string, ws *Workspace, seen *Seen, cache *IOCache, m Renamer) RenameSymbol {
	return RenameSymbol{Root: root, WS: ws, Seen: seen, Cache: cache, LSP: m, plans: &renamePlans{}}
}

func (RenameSymbol) Name() string { return "rename_symbol" }

// WithSeen and BoundSeen make the tool a SeenBinder.
func (t RenameSymbol) WithSeen(s *Seen) Tool { t.Seen = s; return t }
func (t RenameSymbol) BoundSeen() *Seen      { return t.Seen }
func (RenameSymbol) Description() string {
	return "Rename a symbol (function, type, method, variable…) and every reference to it across the project, in one call, through the language server. Prefer this to editing each use by hand."
}
func (RenameSymbol) Mutating() bool { return true }
func (RenameSymbol) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"A file that declares or uses the symbol"},"symbol":{"type":"string","description":"Its current name"},"line":{"type":"integer","description":"Line it appears on, to pick between same-named symbols"},"new_name":{"type":"string"}},"required":["path","symbol","new_name"],"additionalProperties":false}`)
}

type renameInput struct {
	Path    string `json:"path"`
	Symbol  string `json:"symbol"`
	Line    int    `json:"line,omitempty"`
	NewName string `json:"new_name"`
	// Planned is filled in by Plan, never by the model.
	Planned []string `json:"planned_files,omitempty"`
}

func (in renameInput) key() string {
	return fmt.Sprintf("%q %q %d %q", filepath.Clean(in.Path), in.Symbol, in.Line, in.NewName)
}

// renameFile is one file of a plan.
type renameFile struct {
	Path          string // absolute
	Before, After []byte
	Edits         int
	display       string
	mode          os.FileMode
}

type renamePlan struct {
	oldName, newName string
	files            []renameFile
}

func (p *renamePlan) displays() []string {
	out := make([]string, len(p.files))
	for i, f := range p.files {
		out[i] = f.display
	}
	return out
}

// maxRenamePlans bounds the plans kept.
const maxRenamePlans = 8

type renamePlans struct {
	mu    sync.Mutex
	byKey map[string]*renamePlan
	order []string
}

func (s *renamePlans) put(k string, p *renamePlan) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byKey == nil {
		s.byKey = map[string]*renamePlan{}
	}
	s.order = append(slices.DeleteFunc(s.order, func(o string) bool { return o == k }), k)
	s.byKey[k] = p
	if len(s.order) > maxRenamePlans {
		delete(s.byKey, s.order[0])
		s.order = s.order[1:]
	}
}

func (s *renamePlans) get(k string) *renamePlan {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byKey[k]
}

// planned is the input's plan, when the files it lists are the plan's: a
// call rewritten after planning has none.
func (t RenameSymbol) planned(input json.RawMessage) (renameInput, *renamePlan, error) {
	var in renameInput
	if err := decode(input, &in); err != nil {
		return in, nil, err
	}
	p := t.plans.get(in.key())
	if p == nil || !slices.Equal(p.displays(), in.Planned) {
		return in, nil, errors.New("the rename call changed after its files were worked out; nothing was written. Call rename_symbol again")
	}
	return in, p, nil
}

// Plan asks the language server for the rename and returns the input with
// the files it would change. Nothing is written. A file the session may
// not write fails the whole rename.
func (t RenameSymbol) Plan(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
	var in renameInput
	if err := decode(input, &in); err != nil {
		return nil, err
	}
	in.Planned = nil
	if in.Path == "" || in.Symbol == "" || in.NewName == "" {
		return nil, errors.New("rename_symbol needs path, symbol and new_name")
	}
	if strings.ContainsAny(in.NewName, "\r\n") || in.NewName == in.Symbol {
		return nil, fmt.Errorf("new_name %q is not a different name on one line", in.NewName)
	}
	if t.WS != nil && !t.WS.Local() {
		return nil, errors.New("rename_symbol needs the files on this machine; the language server cannot see a remote workspace")
	}
	root := rootOf(t.Root, t.WS)
	abs, err := resolveWriteOn(t.WS, t.Root, in.Path)
	if err != nil {
		return nil, err
	}
	var files []renameFile
	err = t.LSP.RenameEach(ctx, abs, in.Symbol, in.Line, in.NewName, func(path string, before, after []byte, edits int) {
		files = append(files, renameFile{Path: path, Before: before, After: after, Edits: edits})
	})
	if err != nil {
		return nil, err
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	p := &renamePlan{oldName: in.Symbol, newName: in.NewName}
	for _, f := range files {
		// A server may answer with resolved paths for a project reached
		// through a link.
		if rel, err := filepath.Rel(realRoot, f.Path); err == nil && realRoot != "" && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			f.Path = filepath.Join(root, rel)
		}
		if _, err := resolveWriteOn(t.WS, t.Root, f.Path); err != nil {
			return nil, fmt.Errorf("the rename was refused and nothing was written: it would change %s: %w", f.Path, err)
		}
		st, err := statOf(ctx, t.WS, f.Path)
		if err != nil {
			return nil, err
		}
		f.display, f.mode = displayPath(root, f.Path), st.Mode().Perm()
		if err := t.check(ctx, f); err != nil {
			return nil, err
		}
		p.files = append(p.files, f)
	}
	sort.Slice(p.files, func(i, j int) bool { return p.files[i].display < p.files[j].display })
	t.plans.put(in.key(), p)
	in.Planned = p.displays()
	return json.Marshal(in)
}

// check reports why f may no longer be written as planned.
func (t RenameSymbol) check(ctx context.Context, f renameFile) error {
	if err := t.Seen.CheckAt(ctx, t.WS, f.Path, f.display, "edit"); err != nil {
		return err
	}
	now, err := readFileOf(ctx, t.WS, f.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, f.Before) {
		return fmt.Errorf("%s changed since the rename was worked out; nothing was written. Call rename_symbol again", f.display)
	}
	return checkWriteSize("the renamed "+f.display, len(f.After), "rename in smaller steps")
}

// Guard asks, whatever the mode, when any file is one of janetcode's own
// control surfaces, as edit_file does.
func (t RenameSymbol) Guard(input json.RawMessage) (bool, string) {
	var in renameInput
	_ = json.Unmarshal(input, &in)
	for _, p := range in.Planned {
		b, _ := json.Marshal(map[string]string{"path": p})
		if ask, why := guardSelfModify(rootOf(t.Root, t.WS), b); ask {
			return ask, why
		}
	}
	return false, ""
}

// Touches reports every file the rename writes. It also answers for the
// call as the model sent it, without the planned files; with no plan it
// names none.
func (t RenameSymbol) Touches(input json.RawMessage) ([]string, error) {
	var in renameInput
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	paths := in.Planned
	if p := t.plans.get(in.key()); p != nil {
		paths = p.displays()
	}
	var out []string
	for _, p := range paths {
		abs, err := resolveWriteOn(t.WS, t.Root, p)
		if err != nil {
			return nil, err
		}
		out = append(out, abs)
	}
	return out, nil
}

// Preview is a unified diff per file.
func (t RenameSymbol) Preview(_ context.Context, input json.RawMessage) (string, error) {
	_, p, err := t.planned(input)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, f := range p.files {
		before, _ := decodeText(f.Before)
		after, _ := decodeText(f.After)
		b.WriteString(diff.Unified(f.display, before, after, 3))
	}
	return b.String(), nil
}

func (t RenameSymbol) Run(ctx context.Context, input json.RawMessage) (string, error) {
	_, p, err := t.planned(input)
	if err != nil {
		return "", NoChange(err)
	}
	// Every file is checked again before the first is written.
	for _, f := range p.files {
		if _, err := resolveWriteOn(t.WS, t.Root, f.Path); err != nil {
			return "", NoChange(err)
		}
		if err := t.check(ctx, f); err != nil {
			return "", NoChange(err)
		}
	}
	for i, f := range p.files {
		if err := writeNewFileOf(ctx, t.WS, f.Path, f.After, f.mode); err != nil {
			for _, w := range p.files[:i] {
				_ = writeNewFileOf(context.WithoutCancel(ctx), t.WS, w.Path, w.Before, w.mode)
			}
			return "", fmt.Errorf("writing %s failed (%v); the files already written were restored", f.display, err)
		}
	}
	var out strings.Builder
	paths, edits := make([]string, len(p.files)), 0
	for i, f := range p.files {
		t.Cache.Drop(f.Path)
		t.Seen.Record(f.Path, f.After)
		paths[i] = f.Path
		edits += f.Edits
		fmt.Fprintf(&out, "\n%s: %d", f.display, f.Edits)
	}
	t.LSP.Written(ctx, paths...)
	return fmt.Sprintf("Renamed %s to %s: %d edits in %d files%s", p.oldName, p.newName, edits, len(p.files), out.String()), nil
}
