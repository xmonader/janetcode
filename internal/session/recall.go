// Walking one project's earlier sessions, for the model's own search of
// them (agent.SessionsTool). /search and /history read with Search.
package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// EachInProject calls fn with each session recorded for cwd, newest
// first, until fn returns false or ctx is done. The session skip is left
// out. One session is in memory at a time.
//
// words (lowercase) spare the parse: a file that does not hold all of
// them anywhere cannot hold them in one message. Only words that JSON
// writes as they are can rule a file out.
func EachInProject(ctx context.Context, dir, cwd, skip string, words []string, fn func(*Session) bool) error {
	ids, err := sessionIDs(dir)
	if err != nil {
		return err
	}
	var plain [][]byte
	for _, w := range words {
		if jsonPlain(w) {
			plain = append(plain, []byte(w))
		}
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, id+".jsonl")
		if id == skip || !mayMatch(path, cwd, plain) {
			continue
		}
		s, _, _, err := open(path, id, inCwd(cwd))
		if err != nil {
			continue
		}
		if !fn(s) {
			break
		}
	}
	return nil
}

// jsonPlain reports whether w reads the same inside a JSON string as
// outside one, in any case.
func jsonPlain(w string) bool {
	return strings.IndexFunc(w, func(r rune) bool {
		return r < ' ' || r > '~' || strings.ContainsRune(`"\<>&`, r)
	}) < 0
}

// mayMatch reads as little of a session file as it takes to rule it out:
// the metadata line for another project's, the bytes for one that lacks a
// word.
func mayMatch(path, cwd string, words [][]byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReader(f)
	first, err := r.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	var l line
	if json.Unmarshal(first, &l) != nil || l.Meta == nil || !SameDir(l.Meta.Cwd, cwd) {
		return false
	}
	if len(words) == 0 {
		return true
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		return false
	}
	low := bytes.ToLower(append(first, rest...))
	for _, w := range words {
		if !bytes.Contains(low, w) {
			return false
		}
	}
	return true
}
