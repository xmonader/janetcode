package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/xmonader/janetcode/internal/webui"
)

// liveOptions lets --web start further sessions: each is this binary again,
// with the flags this process was started with.
func liveOptions(o *options, launchDir string) *webui.LiveOptions {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	return &webui.LiveOptions{Command: func(l webui.LiveLaunch) *exec.Cmd {
		return exec.Command(exe, liveArgs(o, l, launchDir)...)
	}}
}

// liveArgs are the flags of a live session: what this process was started
// with, on the model the page shows now. Where the page has since narrowed
// a permission or a confinement, the child starts narrowed too; where it
// has widened one, the child does not. The address, the prompt, the session
// to resume and the token are not inherited.
func liveArgs(o *options, l webui.LiveLaunch, launchDir string) []string {
	run := *o
	run.provider, run.model, run.effort = l.Provider, l.Model, l.Effort
	run.yolo = o.yolo && l.AutoApprove
	run.autoMode = o.autoMode && l.AutoMode
	run.autoEdits = o.autoEdits && l.AutoEdits
	if l.ReadOnly || l.PlanMode {
		run.yolo, run.autoMode, run.autoEdits, run.readonly = false, false, false, true
	}
	run.dryRun = o.dryRun || l.DryRun
	if l.Explicit {
		run.fileMode = "explicit"
	}
	// A relative path meant the directory janetcode was started in, which
	// is not where the child runs after a /cd.
	abs := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(launchDir, p)
	}
	run.admit, run.attach = nil, nil
	for _, p := range o.admit {
		run.admit = append(run.admit, abs(p))
	}
	for _, p := range o.attach {
		run.attach = append(run.attach, abs(p))
	}
	if file, ok := strings.CutPrefix(run.appendSystem, "@"); ok {
		run.appendSystem = "@" + abs(file)
	}
	// Last wins: approval the configuration file turns on, but this
	// session no longer runs under, stays off.
	run.sets = append(stringList(nil), o.sets...)
	if !l.AutoApprove {
		run.sets = append(run.sets, "auto_approve=false")
	}
	if l.Sandbox != "" {
		run.sets = append(run.sets, "sandbox="+l.Sandbox)
	}

	args := []string{"--web", "--web-addr=127.0.0.1:0"}
	args = append(args, bgPermissionArgs(&run)...)
	args = append(args, bgRunArgs(&run)...)
	if o.trustLevel != "" {
		args = append(args, "--trust="+o.trustLevel)
	}
	if o.themeFlag != "" {
		args = append(args, "--theme="+o.themeFlag)
	}
	for _, d := range o.addDir {
		args = append(args, "--add-dir="+abs(d))
	}
	if l.Resume != "" {
		args = append(args, "--resume="+l.Resume)
	}
	return args
}

// liveWebOptions is the live-session part of the web server's options: a
// child is told apart and starts none of its own.
func liveWebOptions(opts *webui.Options, o *options, child *webui.Child, launchDir string) {
	if child != nil {
		opts.Child = child
		return
	}
	opts.Live = liveOptions(o, launchDir)
}
