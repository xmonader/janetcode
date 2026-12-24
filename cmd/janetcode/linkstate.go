package main

import (
	"os"
	"path/filepath"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/memory"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/trust"
)

// adoptLinkState moves what is on record for a project under the link it
// was reached through to its real name, which the program goes by now:
// memory, prompt history, kept tool outputs, hints and permission counts
// are renamed, approvals copied. What the real name already has stays.
func adoptLinkState(link, real, cfgDir, sessDir string) {
	move := func(from, to string) {
		if from == to {
			return
		}
		if _, err := os.Lstat(to); os.IsNotExist(err) {
			_ = os.Rename(from, to) // nothing there to move, most often
		}
	}
	dataDir := filepath.Dir(sessDir)
	was, is := memory.Key(link), memory.Key(real)
	for _, n := range []string{"", "inbox-"} {
		move(filepath.Join(dataDir, "memory", n+was), filepath.Join(dataDir, "memory", n+is))
	}
	for _, d := range []string{"permissions", "hints"} {
		move(filepath.Join(cfgDir, d, was+".json"), filepath.Join(cfgDir, d, is+".json"))
	}
	from, to := session.ArchiveDir(sessDir, link), session.ArchiveDir(sessDir, real)
	move(from, to)
	history := func(archive string) string {
		return filepath.Join(dataDir, "history", filepath.Base(archive)+".jsonl")
	}
	move(history(from), history(to))
	_ = trust.Store{Path: filepath.Join(cfgDir, "mcp-trust.json")}.Adopt(link, real)
}

// adoptLink is adoptLinkState with the user's own directories.
func adoptLink(link, real string) {
	cfgPath, err := config.Path()
	if err != nil {
		return
	}
	if sessDir, err := session.Dir(); err == nil {
		adoptLinkState(link, real, filepath.Dir(cfgPath), sessDir)
	}
}
