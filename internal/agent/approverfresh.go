package agent

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Auto mode lets the agent edit files without asking, and the approver
// model is shown a command and not the files it runs. So a script or build
// file written in this session, then run, would be arbitrary code nobody
// looked at. Such a command goes to the user. Test code is not covered:
// running the tests just written is what the approver is for.

// buildFiles are the files that say what a build tool runs, by program.
var buildFiles = map[string][]string{
	"make": {"Makefile", "makefile", "GNUmakefile", "*.mk"}, "gmake": {"Makefile", "makefile", "GNUmakefile", "*.mk"},
	"just": {"justfile", "Justfile", ".justfile"},
	"npm":  {"package.json"}, "pnpm": {"package.json"}, "yarn": {"package.json"}, "bun": {"package.json"},
	"deno": {"deno.json", "deno.jsonc"}, "cargo": {"Cargo.toml", "build.rs"},
	"mvn": {"pom.xml"}, "mvnw": {"pom.xml", "mvnw"}, "gradle": {"*.gradle", "*.gradle.kts"}, "gradlew": {"*.gradle", "*.gradle.kts", "gradlew"},
	"composer": {"composer.json"}, "bundle": {"Gemfile"}, "mix": {"mix.exs"}, "dotnet": {"*.csproj", "*.fsproj", "*.props", "*.targets"},
	"eslint": {"eslint.config.*", ".eslintrc*", "package.json"}, "prettier": {"prettier.config.*", ".prettierrc*", "package.json"},
	"jest": {"jest.config.*", "package.json"}, "vitest": {"vitest.config.*", "vite.config.*"},
	"swift": {"Package.swift"}, "uv": {"pyproject.toml", "setup.py"}, "poetry": {"pyproject.toml", "setup.py"},
}

// runsFresh is why a command that runs a file of the project changed in
// this session must go to the user, or "".
func (g *gate) runsFresh(prog, name string, args []string) string {
	var runs []string
	at := func(p string) string {
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Join(g.dir, p)
	}
	if strings.Contains(prog, "/") {
		runs = append(runs, at(prog))
	}
	sub, rest := firstArg(args)
	switch base := versionTail.ReplaceAllString(name, ""); base {
	case "python", "pypy", "node", "nodejs", "perl", "ruby", "php", "lua", "tclsh", "rscript", "julia":
		if len(args) > 0 && sub != "" && args[0] != "-m" {
			runs = append(runs, at(sub))
		}
	case "go", "uv", "poetry":
		if sub == "run" {
			for _, a := range rest {
				if !strings.HasPrefix(a, "-") {
					runs = append(runs, at(a))
				}
			}
		}
	}
	// A tool finds its build file in a directory above, too.
	for _, pattern := range buildFiles[name] {
		for dir := g.dir; ; dir = filepath.Dir(dir) {
			found, _ := filepath.Glob(filepath.Join(dir, pattern))
			runs = append(runs, found...)
			if rel, err := filepath.Rel(g.root, dir); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				break
			}
		}
	}
	for _, p := range runs {
		if g.fresh(p) {
			return "runs a file changed in this session: " + filepath.Base(p)
		}
	}
	return ""
}

// changedSince reports whether the file at p, or for a directory a file
// right in it, was modified after since or is among changed. What cannot
// be looked at counts as changed.
func changedSince(since time.Time, changed map[string]bool) func(string) bool {
	return func(p string) bool {
		if changed[p] {
			return true
		}
		st, err := os.Stat(p)
		if err != nil {
			return true
		}
		if !st.IsDir() {
			return st.ModTime().After(since)
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return true
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || !e.IsDir() && (changed[filepath.Join(p, e.Name())] || info.ModTime().After(since)) {
				return true
			}
		}
		return false
	}
}

// approverFresh is changedSince for this session: what its file tools
// changed, earlier runs of a resumed session included, and anything
// modified since this process set the session up, a shell command's work
// included.
func (a *Agent) approverFresh(root string) func(string) bool {
	changed := map[string]bool{}
	for _, c := range a.Changes() {
		p := c.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		changed[filepath.Clean(p)] = true
	}
	return changedSince(processStart, changed)
}

// processStart is taken a little early: file times are coarser than clocks.
var processStart = time.Now().Add(-2 * time.Second)
