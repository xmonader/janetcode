package perm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/xdg"
)

// Some files are not work. A shell startup file, a git hook, an .npmrc,
// a key under .ssh: writing one of them changes what happens the next
// time the user opens a terminal, commits, publishes or connects, long
// after this session ended and with nobody watching. The modes that make
// a session comfortable — /edits, /auto, a saved allow rule — exist so
// ordinary edits stop asking, and none of them was ever meant to cover
// these. The same holds for a toolchain's own settings, which a build or
// package tool reads without the command line naming them, to choose the
// wrapper, plugin, hook or download it runs. A project's own build code
// (package.json, a Makefile, build.rs, gradlew) is not in the set:
// changing it is the work, and the command that runs it is judged when it
// runs.
//
// So they are carved out the way janetcode's own control files already
// are (see tool.SelfPath): a write to one asks, whatever the mode, and
// the prompt says which path it is asking about. Only Allow all (/yolo),
// chosen by a user who is there to answer, waives it.
//
// The set is data, so a project or a person can add to it:
// protected_paths in config.json is appended to these defaults, never
// replaces them.

// DefaultProtectedPaths are the paths protected everywhere. A pattern is
// matched with Match (see perm.Match), so * spans anything, including
// separators: "**/.ssh/**" is every .ssh directory anywhere. A leading ~
// is the user's home directory, and a pattern ending in /* or /** also
// matches the directory itself.
var DefaultProtectedPaths = []string{
	// Shell startup files and profiles: what the next terminal runs.
	"~/.bashrc", "~/.bash_profile", "~/.bash_login", "~/.bash_logout", "~/.profile",
	"~/.zshrc", "~/.zshenv", "~/.zprofile", "~/.zlogin", "~/.zlogout",
	"~/.kshrc", "~/.cshrc", "~/.tcshrc", "~/.inputrc",
	"~/.config/fish/**", "~/.config/zsh/**",
	"/etc/profile", "/etc/profile.d/**", "/etc/bash.bashrc", "/etc/zshenv", "/etc/zsh/**", "/etc/environment",
	// git: config decides what a commit does, hooks run on every commit.
	"**/.git/config", "**/.git/hooks/**", "~/.gitconfig", "~/.config/git/**",
	"**/.gitconfig", "**/.config/git/config",
	// The rest of what points git at its config and hooks: a .git file
	// naming another directory, commondir, and the config of a worktree
	// or a submodule.
	"**/.git", "**/.git/commondir", "**/.git/config.worktree",
	"**/.git/worktrees/*/config", "**/.git/worktrees/*/config.worktree", "**/.git/worktrees/*/commondir",
	"**/.git/modules/*/config", "**/.git/modules/*/hooks/**", "**/.git/modules/*/commondir",
	// What runs on a commit, or on entering the directory.
	"**/.husky/**", "**/.envrc", "~/.config/direnv/**",
	"**/.pre-commit-config.yaml", "**/.pre-commit-config.yml",
	// Toolchain settings.
	"**/.cargo/config", "**/.cargo/config.toml",
	"**/.yarn/releases/**", "**/.yarn/plugins/**", "**/.pnp.cjs", "**/.pnp.js", "**/.pnp.loader.mjs",
	"**/.pnpmfile.js", "**/.pnpmfile.cjs", "**/.pnpmfile.mjs", "**/bunfig.toml", "**/.bunfig.toml",
	"**/.bazelrc", "**/.bazelrc.user", "**/user.bazelrc", "**/.bazelversion", "**/.bazeliskrc",
	"**/tools/bazel", "**/tools/bazel.*",
	// A project's own gradle.properties is mostly versions, and editing it
	// is ordinary work; the user's reaches every build.
	"~/.gradle/gradle.properties", "~/.gradle/init.gradle", "~/.gradle/init.gradle.kts", "~/.gradle/init.d/**", "**/gradle/wrapper/**",
	"**/.mvn/extensions.xml", "**/.mvn/jvm.config", "**/.mvn/maven.config", "**/.mvn/wrapper/**",
	"**/mise.toml", "**/.mise.toml", "**/mise.*.toml", "**/.mise.*.toml",
	"**/mise/config.toml", "**/mise/config.*.toml", "**/mise/conf.d/*.toml", "**/.mise/**", "**/.config/mise/**",
	// Publishing and package credentials.
	"**/.npmrc", "**/.yarnrc", "**/.yarnrc.yml", "**/.pypirc", "**/.netrc", "**/_netrc",
	"~/.cargo/credentials", "~/.cargo/credentials.toml", "~/.docker/config.json",
	"~/.gem/credentials", "~/.config/gh/hosts.yml",
	// Keys and cloud credentials.
	"**/.ssh/**", "**/.aws/credentials", "**/.aws/config", "~/.gnupg/**", "~/.kube/config",
	// Who may log in, and as whom. /private is where macOS keeps /etc.
	"/etc/sudoers", "/etc/sudoers.d/**", "/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d/**",
	"/private/etc/sudoers", "/private/etc/sudoers.d/**", "/private/etc/ssh/sshd_config", "/private/etc/ssh/sshd_config.d/**",
	// janetcode's own permission record. The rest of .janetcode/ and the
	// config directory are already guarded by tool.SelfPath; this one is
	// named here too so the set reads as what it is.
	"**/.janetcode/permissions.json",
	// Worktree setup runs commands on creation and removal.
	"**/.janetcode/worktree.json",
	// Anything that runs at login or on a timer.
	"~/Library/LaunchAgents/**", "~/.config/systemd/user/**", "/etc/systemd/system/**", "/etc/cron.d/**", "~/.config/autostart/**",
}

// Protected is a set of protected path patterns: the defaults, the ones
// configuration added, and the two that can only be known at runtime —
// the trust store (which records what the user approved) and janetcode's
// own binary when it sits inside the workspace, since overwriting it is
// the shortest path from "may edit files here" to "may do anything".
//
// The zero Protected protects nothing, so a caller that never sets one
// up behaves exactly as before.
type Protected struct {
	patterns []string
}

// lefthookPaths are the names lefthook reads its config under: with or
// without the leading dot, shared or local, in each format it takes.
func lefthookPaths() []string {
	var out []string
	for _, name := range []string{"lefthook", ".lefthook", "lefthook-local", ".lefthook-local"} {
		for _, ext := range []string{"yml", "yaml", "json", "jsonc", "toml"} {
			out = append(out, "**/"+name+"."+ext)
		}
	}
	return out
}

func init() { DefaultProtectedPaths = append(DefaultProtectedPaths, lefthookPaths()...) }

// NewProtected builds the set: the defaults, then extra from
// configuration, then the runtime paths. extra is appended, so a
// configured list adds to the defaults and cannot take anything out.
func NewProtected(extra []string) *Protected {
	p := &Protected{}
	p.patterns = append(p.patterns, DefaultProtectedPaths...)
	for _, s := range extra {
		if s = strings.TrimSpace(s); s != "" {
			p.patterns = append(p.patterns, s)
		}
	}
	if dir, err := xdg.ConfigDir(os.Getenv); err == nil && dir != "" {
		p.patterns = append(p.patterns, filepath.Join(dir, "mcp-trust.json"), filepath.Join(dir, "extensions.json"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if abs, err := filepath.Abs(exe); err == nil {
			p.patterns = append(p.patterns, abs)
		}
	}
	return p
}

// Patterns lists the set, for /permissions and the doctor.
func (p *Protected) Patterns() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.patterns...)
}

// MatchPath reports whether an absolute path is protected, and by which
// pattern.
func (p *Protected) MatchPath(abs string) (string, bool) {
	if p == nil || abs == "" {
		return "", false
	}
	abs = filepath.ToSlash(filepath.Clean(abs))
	for _, pat := range p.patterns {
		if matchProtected(pat, abs) {
			return pat, true
		}
	}
	return "", false
}

// foldCase says paths are compared without regard to case: the default
// filesystems of macOS and Windows are case-insensitive, so there
// ~/.SSH/authorized_keys and .GIT/hooks/pre-commit are the protected
// files themselves, and a case-sensitive match waved them through. A
// variable so a test can exercise either answer on any OS.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// matchProtected matches one pattern against a cleaned, slash-separated
// path. A pattern ending in /* or /** also matches the directory itself,
// so "~/.ssh/**" protects ~/.ssh as well as what is in it.
func matchProtected(pattern, abs string) bool {
	pattern = filepath.ToSlash(expandHome(strings.TrimSpace(pattern)))
	if pattern == "" {
		return false
	}
	if foldCase {
		pattern, abs = strings.ToLower(pattern), strings.ToLower(abs)
	}
	if Match(pattern, abs) {
		return true
	}
	for _, suffix := range []string{"/**", "/*"} {
		if dir, ok := strings.CutSuffix(pattern, suffix); ok && Match(dir, abs) {
			return true
		}
	}
	return false
}

// expandHome turns a leading ~ or $HOME into the home directory.
func expandHome(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}
	switch {
	case s == "~":
		return home
	case strings.HasPrefix(s, "~/"):
		return home + s[1:]
	case strings.HasPrefix(s, "$HOME"):
		return home + strings.TrimPrefix(s, "$HOME")
	}
	return s
}

// Writes returns the first protected path a call would write to, with
// the pattern that protects it: the path itself for a file tool, and
// every target shell.WriteTargets finds for a command, so a redirect or
// a `cp` into a protected path is caught the same way an edit_file is.
func (p *Protected) Writes(c Call) (path, pattern string, ok bool) {
	if p == nil {
		return "", "", false
	}
	for _, t := range writeTargets(c) {
		if pat, hit := p.MatchPath(t); hit {
			return t, pat, true
		}
		// A write follows symlinks, so a path is also judged by where it
		// lands: `scripts -> .git/hooks` inside the workspace makes
		// scripts/pre-commit an ordinary-looking path that writes a git
		// hook, and the file tools' confinement lets it through since the
		// target is still inside the workspace. The spelled path is
		// checked first so a protected home under a symlinked prefix
		// (macOS's /var) still matches as written.
		if real := resolveReal(t); real != t {
			if pat, hit := p.MatchPath(real); hit {
				return real, pat, true
			}
		}
	}
	return "", "", false
}

// resolveReal is abs with its symlinks resolved: all of them when the
// path exists, and otherwise those of the deepest ancestor that does,
// with the missing tail put back on, since a write usually creates the
// file. A link whose target does not exist yet is followed too, as the
// write that creates the target follows it. It returns abs unchanged when
// nothing resolves.
func resolveReal(abs string) string {
	for range maxLinks {
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			return real
		}
		abs = resolveParent(abs)
		target, err := os.Readlink(abs)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(abs), target)
		}
		abs = filepath.Clean(target)
	}
	return abs
}

// maxLinks bounds how many links one path is followed through.
const maxLinks = 40

// resolveParent resolves the links of abs's deepest existing ancestor.
func resolveParent(abs string) string {
	rest := ""
	dir := abs
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
	}
}

// SkipsHooks begins the reason for a git command that runs with its hooks
// switched off.
const SkipsHooks = "skips git hooks: "

// Reason is the line a prompt shows for a protected write, or "" when
// the call touches none. It is phrased as the warning it becomes:
// "protected path: ~/.zshenv".
//
// A command that switches git's hooks off (see shell.HookSkip) is named
// here too, as "skips git hooks: git commit -n": a saved bash(git commit *)
// was given for a commit the repository's checks look at, so it asks
// wherever a protected write would.
//
// A protected write is the one move whose consequences outlive the session
// — the next shell, the next commit, the next publish — and the set is
// small enough that a session doing ordinary work never meets it. Who may
// waive it is the caller's business (see agent.authorize).
func (p *Protected) Reason(c Call) string {
	if p == nil {
		return ""
	}
	if path, _, ok := p.Writes(c); ok {
		return "protected path: " + ShortenHome(path)
	}
	if how := shell.HookSkip(commandLine(c)); how != "" {
		return SkipsHooks + how
	}
	return ""
}

// commandLine is the shell line a call runs, "" when it runs none.
func commandLine(c Call) string {
	var in struct {
		Command string `json:"command"`
		Action  string `json:"action"`
		Text    string `json:"text"`
	}
	switch c.Tool {
	// monitor starts its command in the same shell bash does.
	case "bash", "monitor":
		if json.Unmarshal(c.Input, &in) == nil {
			return in.Command
		}
	case "terminal":
		// A send types a command line into a persistent shell.
		if json.Unmarshal(c.Input, &in) == nil && in.Action == "send" {
			return in.Text
		}
	}
	return ""
}

// ShortenHome writes a path with the home directory as ~, the way the
// rest of the interface writes one.
func ShortenHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rest
	}
	return path
}

// writeTargets are the absolute paths a call would write to.
func writeTargets(c Call) []string {
	switch c.Tool {
	// A hook that monitor copies into .git/hooks is written all the same.
	case "bash", "monitor", "terminal":
		line := commandLine(c)
		if line == "" {
			return nil
		}
		root := c.Root
		if root == "" && c.Tool != "terminal" {
			root, _ = os.Getwd()
		}
		return shell.WriteTargets(line, root)
	case "apply_patch", "rename_symbol":
		// One call names many files; every one of them is a write target.
		var out []string
		for _, p := range CallPaths(c.Tool, c.Input) {
			if !filepath.IsAbs(p) {
				p = filepath.Join(c.Root, p)
			}
			out = append(out, filepath.Clean(p))
		}
		return out
	case "write_file", "edit_file", "notebook_edit", "ast_edit":
		var in struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(c.Input, &in) != nil || strings.TrimSpace(in.Path) == "" {
			return nil
		}
		abs := in.Path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(c.Root, abs)
		}
		return []string{filepath.Clean(abs)}
	}
	return nil
}

// CallPaths are the files a call that changes several at once names:
// apply_patch in its patch text, rename_symbol in the list its planning
// step added to the input. Nil for any other tool.
func CallPaths(tool string, input json.RawMessage) []string {
	switch tool {
	case "apply_patch":
		return PatchPaths(input)
	case "rename_symbol":
		var in struct {
			Files []string `json:"planned_files"`
		}
		_ = json.Unmarshal(input, &in)
		return in.Files
	}
	return nil
}

// PatchPaths are the files an apply_patch call names (added, deleted,
// updated or moved to), in the order they appear.
func PatchPaths(input json.RawMessage) []string {
	var in struct {
		Input string `json:"input"`
		Patch string `json:"patch"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	text := in.Input
	if strings.TrimSpace(text) == "" {
		text = in.Patch
	}
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		for _, p := range []string{"*** Add File:", "*** Delete File:", "*** Update File:", "*** Move to:"} {
			if rest, ok := strings.CutPrefix(l, p); ok && strings.TrimSpace(rest) != "" {
				out = append(out, strings.TrimSpace(rest))
			}
		}
	}
	return out
}

// HardDeny is the tier no rule reaches: a command that destroys the
// machine (shell.RiskCatastrophic) is refused whatever the allow rules
// and the modes say, and the reason is what the user and the model are
// told. The bash tool refuses these at run time as well; deciding it
// here means an allow rule never even prompts for one.
func HardDeny(c Call) string {
	if c.Tool != "bash" || len(c.Input) == 0 {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(c.Input, &in) != nil || strings.TrimSpace(in.Command) == "" {
		return ""
	}
	if risk, why := shell.Classify(in.Command, c.Root); risk == shell.RiskCatastrophic {
		return why
	}
	return ""
}
