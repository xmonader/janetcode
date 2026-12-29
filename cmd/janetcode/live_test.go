package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/xmonader/janetcode/internal/webui"
)

// A live session runs under what the front was started with, and never
// under more than the front runs under now.
func TestLiveArgsNeverWiden(t *testing.T) {
	start, abs := filepath.FromSlash("/start/here"), filepath.FromSlash("/abs")
	if runtime.GOOS == "windows" {
		start, abs = "C:"+start, "C:"+abs
	}
	o := &options{
		yolo: true, allow: "bash(go test *)", deny: "bash(rm *)", safeMode: true, sandboxOn: true,
		maxCost: 2.5, maxToolCalls: 7, maxWallTime: time.Hour, trustLevel: "untrusted",
		addDir: stringList{"../lib", abs}, sets: stringList{"escalate_after=1"},
		web: true, webAddr: "127.0.0.1:8787", resume: "old", promptText: "hi", cont: true,
	}
	now := webui.LiveLaunch{Provider: "p", Model: "m", Effort: "high", AutoApprove: true}
	got := liveArgs(o, now, start)
	for _, want := range []string{
		"--web", "--web-addr=127.0.0.1:0", "--yolo", "--allow", "bash(go test *)", "--deny", "--safe-mode", "--sandbox",
		"--provider=p", "--model=m", "--effort=high", "--max-cost=2.5", "--max-tool-calls=7", "--max-wall-time=1h0m0s",
		"--trust=untrusted", "--add-dir=" + filepath.Join(start, "..", "lib"), "--add-dir=" + abs, "--set=escalate_after=1",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, no := range []string{"--readonly", "--resume=old", "hi", "--continue", "--set=auto_approve=false"} {
		if slices.Contains(got, no) {
			t.Errorf("%q was inherited: %q", no, got)
		}
	}
	if slices.Contains(got, "--web-addr=127.0.0.1:8787") {
		t.Error("the front's address was inherited")
	}

	// The page has since left YOLO, gone read-only, sandboxed, turned on
	// explicit file mode and a dry run.
	got = liveArgs(o, webui.LiveLaunch{ReadOnly: true, Sandbox: "strict", Explicit: true, DryRun: true, Resume: "abc"}, "/")
	for _, want := range []string{"--readonly", "--set=auto_approve=false", "--set=sandbox=strict", "--file-mode=explicit", "--dry-run", "--resume=abc"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if slices.Contains(got, "--yolo") {
		t.Errorf("--yolo after the page left it: %q", got)
	}
	// Turned on in the page is not handed on either.
	got = liveArgs(&options{}, webui.LiveLaunch{AutoApprove: true, AutoMode: true, AutoEdits: true}, "/")
	for _, no := range []string{"--yolo", "--auto", "--auto-edits"} {
		if slices.Contains(got, no) {
			t.Errorf("%q widened the launch flags: %q", no, got)
		}
	}
	// Every argument is one the child's own parser takes.
	fs, _ := newFlagSet()
	if err := fs.Parse(liveArgs(o, webui.LiveLaunch{PlanMode: true, Sandbox: "strict", Resume: "abc"}, "/")); err != nil || fs.NArg() != 0 {
		t.Errorf("parse: %v, %d left over", err, fs.NArg())
	}
}
