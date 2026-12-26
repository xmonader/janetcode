package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/awake"
	"github.com/xmonader/janetcode/internal/cmdresult"
	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/cua"
	"github.com/xmonader/janetcode/internal/doctorfix"
	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/jev"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/lsp"
	"github.com/xmonader/janetcode/internal/managed"
	"github.com/xmonader/janetcode/internal/mcp"
	"github.com/xmonader/janetcode/internal/memory"
	"github.com/xmonader/janetcode/internal/netcfg"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/rates"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/skill"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/treesitter"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/verify"
	"github.com/xmonader/janetcode/internal/worktree"
)

// doctor prints what janetcode found on this machine and whether it can
// work: config, provider credentials, a live model call, directories, git
// and MCP servers. Every row is a fact with a fix hint.
//
// With fix false nothing changes: the safe repairs are listed as "would
// fix: …" and the user decides. With fix true those repairs are carried
// out and each one printed. What counts as safe is internal/doctorfix's
// decision, and it is a narrow one — anything that needs judgement is
// reported here and never touched.
// ctx bounds the whole checkup, not just the model call: a front-end
// that is closing down, or a terminal where ctrl+c was pressed, cancels
// it rather than waiting out the provider timeout.
func doctor(ctx context.Context, w io.Writer, ov config.Overrides, fix bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	failed := 0
	row := func(ok bool, what, detail string) {
		mark := "ok  "
		if !ok {
			mark = "FAIL"
			failed++
		}
		doctorLine(w, mark, what, detail)
	}
	warn := func(what, detail string) { doctorLine(w, "warn", what, detail) }

	fmt.Fprintf(w, "janetcode %s\n\n", version)
	cfgPath, err := config.Path()
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfgPath); err == nil {
		row(true, "config", cfgPath)
	} else {
		doctorLine(w, "info", "config", cfgPath+" does not exist (janetcode --init writes one; env vars work without it)")
	}
	cfg, err := config.Load(ov)
	switch {
	case err != nil && errors.Is(err, config.ErrNoCredentials):
		row(false, "credentials", err.Error())
	case err != nil:
		row(false, "config", err.Error())
	}
	if cfg != nil {
		names := cfg.ProviderNames()
		if len(names) == 0 {
			warn("providers", "none configured; set ANTHROPIC_API_KEY or OPENAI_API_KEY, or run /connect in the TUI")
		}
		for _, n := range names {
			p := cfg.Providers[n]
			keys := len(p.Keys())
			detail := fmt.Sprintf("%s · %s", orDefault(p.BaseURL, "default URL"), textfmt.Plural(keys, "key"))
			if p.Type != n {
				detail = p.Type + " · " + detail
			}
			if p.Type == "anthropic" && p.Bearer() {
				detail += " (sent as a bearer token)"
			}
			if p.Model != "" {
				detail += " · last model " + p.Model
			}
			switch {
			case keys > 0 || !p.NeedsKey():
				row(true, "provider "+n, detail)
			case n == cfg.Provider:
				row(false, "provider "+n, detail+" · no key")
			default:
				// Only the provider in use has to work. The ones --init
				// writes as examples used to fail the checkup six times
				// on a config nobody had touched yet.
				doctorLine(w, "info", "provider "+n, detail+" · no key, not in use")
			}
		}
		// A route that names a provider with no key resolves fine and
		// then fails at the first call, which is exactly the sort of
		// thing this command exists to catch before the call.
		for _, rt := range cfg.RoutableModels() {
			if rt.Model == cfg.Model && rt.Provider == cfg.Provider {
				continue // the selected model is reported on its own below
			}
			p, ok := cfg.Providers[rt.Provider]
			switch {
			case !ok:
				row(false, "route "+rt.Model, "routed to "+rt.Provider+", which is not configured")
			case len(p.Keys()) == 0 && p.NeedsKey():
				doctorLine(w, "info", "route "+rt.Model, "routed to "+rt.Provider+", which has no key; picking this model will fail")
			default:
				row(true, "route "+rt.Model, "→ "+rt.Provider+" ("+rt.Why+")")
			}
		}
		if err == nil {
			row(true, "selected", fmt.Sprintf("%s / %s", cfg.Provider, cfg.Model))
			if cas := netcfg.Added(); len(cas) > 0 {
				sort.Strings(cas)
				row(true, "certificates", "trusted beside the system roots: "+strings.Join(cas, ", "))
			}
			if pol, _ := cfg.EgressPolicy(); pol.Active() {
				row(true, "egress", pol.Describe()+" · bash: "+egressBashReach(cfg))
			}
			if cfg.Decisions != nil {
				d := cfg.Decisions
				key := os.Getenv(d.KeyEnv())
				switch {
				case key == "":
					warn("decisions", "configured ("+d.Model+") but "+d.KeyEnv()+" is empty; advisory triage is off")
				default:
					cl := &jev.Client{BaseURL: d.BaseURL, Key: key, Model: d.Model, Timeout: jev.MaxTimeout, NoBreaker: true}
					start := time.Now()
					_, perr := cl.Evaluate(ctx, "probe", []jev.Question{
						{ID: "ok", Kind: jev.Noul, Instructions: "Does this state contain a question at all?"},
					})
					detail := d.Model + " @ " + orDefault(d.BaseURL, jev.DefaultBaseURL)
					if perr != nil {
						row(false, "decisions", detail+" · probe failed: "+perr.Error())
					} else {
						row(true, "decisions", detail+" · probe answered in "+time.Since(start).Round(time.Millisecond).String())
					}
				}
			}
			theme := cfg.Theme
			if theme == "" {
				theme = "auto"
			}
			n := 0
			if cfg.ThemeSet != nil {
				n = len(cfg.ThemeSet.Names())
			}
			row(true, "theme", fmt.Sprintf("%s (%d themes available; /theme or --inspect themes lists them)", theme, n))
			prov, perr := buildProvider(cfg)
			if perr != nil {
				row(false, "backend", perr.Error())
			} else {
				callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				start := time.Now()
				resp, cerr := prov.Stream(callCtx, llm.Request{Model: cfg.Model, MaxTokens: 16,
					Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "Reply with the single word: ok")}}, nil)
				cancel()
				if cerr != nil {
					row(false, "model call", fmt.Sprintf("%s: %s", cfg.Model, llm.Explain(cerr, cfg.Provider, llm.Remedies{Key: "(run janetcode and /connect, or edit the config)", Model: "with --model"}).String()))
				} else {
					row(true, "model call", fmt.Sprintf("%s answered in %s (%d in / %d out tokens)", cfg.Model, time.Since(start).Round(time.Millisecond), resp.Usage.InputTokens, resp.Usage.OutputTokens))
				}
			}
		}
	}

	// Which parser the repository map will use. Not a failure either way,
	// but it decides whether the map can tell a declaration from the same
	// words in a comment for everything that is not Go.
	if treesitter.Supported("x.py") {
		row(true, "grammars", "tree-sitter compiled in: Python, JavaScript, TypeScript, Rust and C are parsed, not matched")
	} else {
		warn("grammars", "tree-sitter not compiled in; the map reads non-Go languages with regular expressions")
	}

	sessDir, err := session.Dir()
	if err != nil {
		row(false, "sessions dir", err.Error())
	} else if werr := writable(sessDir); werr != nil {
		row(false, "sessions dir", sessDir+": "+werr.Error())
	} else {
		cwd, _ := os.Getwd()
		n := 0
		if infos, lerr := session.List(sessDir, cwd); lerr == nil {
			n = len(infos)
		}
		row(true, "sessions dir", fmt.Sprintf("%s (%d for this directory)", sessDir, n))
	}
	if p, perr := config.Path(); perr == nil {
		dir := filepath.Dir(p)
		if t := rates.Load(dir); t != nil {
			row(true, "prices", fmt.Sprintf("%d models from LiteLLM's rate table, fetched %s ago (config \"prices\" entries win)", len(t.Models), textfmt.Age(time.Since(t.FetchedAt))))
		} else {
			row(true, "prices", "no rate table cached yet; it is fetched in the background on the first run with network (config \"prices\" entries always work)")
		}
	}
	cwd, _ := os.Getwd()
	if branch, ok := prompt.GitBranch(cwd); ok {
		row(true, "git", "repository on "+orDefault(branch, "detached HEAD")+" (undo snapshots and the shell cache use it)")
	} else {
		warn("git", "not a git repository: shell results are never cached here")
	}
	var found []string
	for _, bin := range []string{"git", "gofmt", "python3", "node", "npx", "wl-paste", "xclip", "cua-driver", "open-computer-use"} {
		if _, err := exec.LookPath(bin); err == nil {
			found = append(found, bin)
		}
	}
	if len(found) > 0 {
		row(true, "tools", strings.Join(found, ", ")+" on PATH")
	}
	if cfg != nil && cfg.ComputerUseEnabled() {
		if d, ok := cua.Detect(); ok {
			row(true, "cua", d.Kind+" at "+d.Path+" · /cua doctor")
		} else {
			warn("cua", "computer_use is on but no driver is on PATH")
		}
	}
	if cfg != nil && !cfg.KeepAwakeEnabled() {
		doctorLine(w, "info", "keep-awake", "off in config (\"keep_awake\": false)")
	} else if detail, ok := awake.Default().Report(ctx); ok {
		doctorLine(w, "ok  ", "keep-awake", detail)
	} else {
		warn("keep-awake", detail)
	}
	ts := trust.Store{Path: filepath.Join(filepath.Dir(cfgPath), "mcp-trust.json")}
	gate := &trust.Gate{Store: ts}
	tokens := &mcp.TokenStore{Path: filepath.Join(filepath.Dir(cfgPath), "mcp-auth.json")}
	if cfg != nil {
		for _, name := range sortedNames(cfg.MCPServers) {
			sc := cfg.MCPServers[name]
			row(true, "mcp "+name, "global · "+describeServer(sc)+authNote(tokens, name, sc)+probeServer(ctx, name, sc, cwd, tokens))
		}
	}
	if servers, hash, perr := mcp.LoadProject(cwd); perr != nil {
		row(false, "mcp project", perr.Error())
	} else if len(servers) > 0 {
		trusted := gate.Exec(cwd, ts.Trusted(cwd, hash))
		for _, name := range sortedNames(servers) {
			sc := servers[name]
			detail := "project " + mcp.ProjectFile + " · " + describeServer(sc) + authNote(tokens, name, sc)
			if trusted {
				// Probed only once trusted: starting a project's server
				// runs the project's command.
				detail += probeServer(ctx, name, sc, cwd, tokens)
			} else {
				detail += " · not trusted yet (/trust full or /mcp trust), so not started"
			}
			row(true, "mcp "+name, detail)
		}
	}
	doctorProject(w, row, warn, cfg, cwd, filepath.Dir(cfgPath), sessDir, ts)
	fmt.Fprintln(w)
	repairs := doctorfix.Run(fixEnv(cfgPath, cwd, sessDir, ts), fix)
	printResult(w, repairs)
	if failed > 0 {
		return fmt.Errorf("%s failed", textfmt.Plural(failed, "check"))
	}
	// A repair --fix could not carry out is a failure of the run: the
	// checks passing does not mean the machine is as --fix left it.
	if repairs.Error != "" {
		return errors.New(repairs.Error)
	}
	fmt.Fprintln(w, "all checks passed")
	return nil
}

// fixEnv points the repair pass at this machine's files: the config
// directory, the project, and the directories a feature stops working
// without.
func fixEnv(cfgPath, cwd, sessDir string, ts trust.Store) doctorfix.Env {
	cfgDir := filepath.Dir(cfgPath)
	dirs := []string{filepath.Join(cfgDir, "skills"), filepath.Join(cwd, ".janetcode", "skills")}
	if sessDir != "" {
		dirs = append(dirs, memory.Open(filepath.Dir(sessDir), cwd).Root)
	}
	return doctorfix.Env{ConfigPath: cfgPath, Cwd: cwd, Trust: ts, Dirs: dirs,
		Tokens: &mcp.TokenStore{Path: filepath.Join(cfgDir, "mcp-auth.json")}}
}

// printResult renders what a core command returned for a terminal that
// is not the TUI: the sheet, then the error, the notes and the tips.
// doctorCheck is one line of the checkup, for --doctor --output-format json.
type doctorCheck struct {
	Status string `json:"status"` // ok, fail, warn or info
	Check  string `json:"check"`
	Detail string `json:"detail"`
}

// checkSink stands in for the terminal when the checkup is reported as
// JSON: doctorLine and printResult record into it, and any other text
// written to it (headings, blank lines) is dropped.
type checkSink struct {
	checks  []doctorCheck
	repairs *cmdresult.Result
}

func (c *checkSink) Write(p []byte) (int, error) { return len(p), nil }

// doctorJSON runs the checkup and prints it as one JSON object, for
// scripts and CI. The error is the checkup's own, so the exit status is
// the same as the text form's.
func doctorJSON(ctx context.Context, w io.Writer, ov config.Overrides, fix bool) error {
	sink := &checkSink{}
	err := doctor(ctx, sink, ov, fix)
	if sink.checks == nil && err != nil {
		return err // failed before any check ran
	}
	failed := 0
	for _, c := range sink.checks {
		if c.Status == "fail" {
			failed++
		}
	}
	report := struct {
		Version string            `json:"version"`
		OK      bool              `json:"ok"`
		Failed  int               `json:"failed"`
		Checks  []doctorCheck     `json:"checks"`
		Repairs *cmdresult.Result `json:"repairs,omitempty"`
	}{version, failed == 0 && err == nil, failed, sink.checks, sink.repairs}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if eerr := enc.Encode(report); eerr != nil {
		return eerr
	}
	return err
}

func printResult(w io.Writer, res cmdresult.Result) {
	if s, ok := w.(*checkSink); ok {
		s.repairs = &res
		return
	}
	if res.Sheet != "" {
		fmt.Fprintln(w, res.Sheet)
	}
	if res.Error != "" {
		fmt.Fprintln(w, res.Error)
	}
	for _, n := range res.Notes {
		fmt.Fprintln(w, n)
	}
	for _, t := range res.Tips {
		fmt.Fprintln(w, t)
	}
}

// sortedNames orders a server map so the checkup reads the same twice.
func sortedNames(m map[string]mcp.ServerConfig) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// authNote says whether a remote server has a stored OAuth login; the
// token itself is never printed.
func authNote(tokens *mcp.TokenStore, name string, sc mcp.ServerConfig) string {
	if sc.URL == "" {
		return ""
	}
	if _, ok := tokens.Get(name, sc.URL); ok {
		return " · OAuth login stored"
	}
	if len(sc.Headers) > 0 {
		return " · headers configured"
	}
	return ""
}

// probeTimeout bounds one server's handshake in the checkup.
const probeTimeout = 10 * time.Second

// probeServer starts the server, lists what it offers and stops it. It
// calls no tool: the handshake and the list requests are the whole probe.
func probeServer(ctx context.Context, name string, sc mcp.ServerConfig, cwd string, tokens *mcp.TokenStore) string {
	if os.Getenv("JANETCODE_DOCTOR_NO_PROBE") != "" {
		return ""
	}
	if sc.URL == "" {
		if _, err := exec.LookPath(sc.Command); err != nil {
			return ""
		}
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	c, err := mcp.Start(pctx, name, sc, mcp.Options{Root: cwd, Version: version, Tokens: tokens})
	if err != nil {
		msg, _ := secret.Redact(err.Error())
		return " · probe failed: " + msg
	}
	defer c.Close()
	return fmt.Sprintf(" · answers: %d tools, %d prompts", len(c.Tools()), len(c.Prompts()))
}

func describeServer(sc mcp.ServerConfig) string {
	if sc.URL != "" {
		return "remote " + sc.URL
	}
	if _, err := exec.LookPath(sc.Command); err != nil {
		return "command " + sc.Command + " NOT FOUND in PATH"
	}
	return "command " + sc.Command
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// writable creates dir if needed and checks a file can be written there.
func writable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// doctorProject reports the per-project extras: hooks, verification
// commands, permission rules, skills, memory and language servers. Rows
// fail only for broken files; a missing feature is a note.
func doctorProject(w io.Writer, row func(bool, string, string), warn func(string, string), cfg *config.Config, cwd, cfgDir, sessDir string, ts trust.Store) {
	// Optional things left unset are information, not warnings: no hooks
	// or skills is how most projects are, and a checkup full of [warn]
	// taught people to skim past the one that mattered.
	info := func(what, detail string) { doctorLine(w, "info", what, detail) }
	plural := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %s", n, strings.TrimSuffix(what, "y")+map[bool]string{true: "ies", false: "s"}[strings.HasSuffix(what, "y")])
	}
	gate := &trust.Gate{Store: ts}
	trustNote := func(approved bool, cmd string) string {
		if gate.Exec(cwd, approved) {
			return "trusted"
		}
		return "not trusted yet (/trust full, or " + cmd + " in the TUI)"
	}
	if st := gate.State(cwd); len(st.Caps) == 0 {
		info("trust", "the project ships no skills, hooks, MCP servers or other capability files")
	} else {
		detail := fmt.Sprintf("%s (%s) · governs %s · /trust or --inspect trust for the list", st.Level, st.Source, strings.Join(capKinds(st), ", "))
		if st.Decided {
			row(true, "trust", detail)
		} else {
			warn("trust", detail+" · nothing from the project is used until a level is chosen")
		}
	}

	global := 0
	if cfg != nil {
		global = cfg.Hooks.Len()
	}
	if hooks, hash, err := hook.LoadProject(cwd); err != nil {
		row(false, "hooks", err.Error())
	} else {
		n := hooks.Len()
		switch {
		case n > 0:
			row(true, "hooks", fmt.Sprintf("%s in %s · %s · %d global", plural(n, "hook"), hook.ProjectFile, trustNote(ts.Trusted(trust.HooksKey(cwd), hash), "/hooks trust"), global))
		case global > 0:
			row(true, "hooks", fmt.Sprintf("%d global, none in %s", global, hook.ProjectFile))
		default:
			info("hooks", "none configured (config \"hooks\" or "+hook.ProjectFile+")")
		}
	}

	if vc, hash, err := verify.Load(cwd); err != nil {
		row(false, "verify", err.Error())
	} else if len(vc.Commands) == 0 {
		info("verify", "no verification commands ("+verify.ProjectFile+"; /verify set <cmd> adds one)")
	} else {
		row(true, "verify", fmt.Sprintf("%s in %s · %s", plural(len(vc.Commands), "command"), verify.ProjectFile, trustNote(ts.Trusted(trust.VerifyKey(cwd), hash), "/verify trust")))
	}

	if wc, hash, err := worktree.LoadProject(cwd); err != nil {
		row(false, "worktree setup", err.Error())
	} else if hash != "" {
		wtTrustDir := cwd
		if mainRoot, _, merr := worktree.MainCheckout(context.Background(), cwd); merr == nil {
			wtTrustDir = mainRoot
		}
		row(true, "worktree setup", fmt.Sprintf("%d copy pattern(s), %s · %s", len(wc.Copy), plural(len(wc.Setup), "setup command"), trustNote(ts.Trusted(trust.WorktreeKey(wtTrustDir), hash), "/worktree trust")))
	}

	if pol, err := managed.Load(os.Getenv); err != nil {
		row(false, "managed policy", err.Error())
	} else if pol == nil {
		info("managed policy", "none ("+managed.SystemPath()+")")
	} else {
		row(true, "managed policy", strings.Join(pol.Summary(), " · "))
	}

	if rules, hash, err := perm.LoadProject(cwd); err != nil {
		row(false, "permissions", err.Error())
	} else if len(rules.Allow)+len(rules.Deny)+len(rules.Ask) == 0 {
		n := 0
		if cfg != nil {
			n = len(cfg.Permissions.Allow) + len(cfg.Permissions.Deny) + len(cfg.Permissions.Ask)
		}
		if n > 0 {
			row(true, "permissions", fmt.Sprintf("%s in the config, none in %s", plural(n, "rule"), perm.ProjectFile))
		} else {
			info("permissions", "no rules; every mutating tool asks (or use --yolo)")
		}
	} else {
		counts := fmt.Sprintf("%d allow / %d deny", len(rules.Allow), len(rules.Deny))
		if len(rules.Ask) > 0 {
			counts += fmt.Sprintf(" / %d ask", len(rules.Ask))
		}
		detail := counts + " in " + perm.ProjectFile
		if len(rules.Allow) > 0 {
			detail += " · allow rules " + trustNote(ts.Trusted(trust.PermissionsKey(cwd), hash), "/permissions trust")
		}
		row(true, "permissions", detail)
	}

	skills := skill.Load(cwd, cfgDir)
	if len(skills) == 0 {
		info("skills", "none found (.janetcode/skills, "+filepath.Join(cfgDir, "skills")+", .claude/skills)")
	} else {
		by := map[string]int{}
		for _, sk := range skills {
			by[sk.Source]++
		}
		detail := fmt.Sprintf("%s (%d project, %d global, %d claude)", plural(len(skills), "skill"), by["project"], by["global"], by["claude"])
		if by["project"]+by["claude"]+by["agents"] > 0 && !gate.Instructions(cwd) {
			detail += " · the project's are not used until it is trusted (/trust instructions)"
		}
		row(true, "skills", detail)
	}
	for _, sk := range skills {
		if sk.Blocked {
			row(false, "skill "+sk.Name, "blocked: "+skill.Blocking(sk.Findings)[0].String()+" in "+sk.Path)
		} else if len(sk.Findings) > 0 {
			info("skill "+sk.Name, fmt.Sprintf("%s: %s", plural(len(sk.Findings), "scan warning"), sk.Findings[0]))
		}
	}
	if profiles := skill.LoadProfiles(cwd, cfgDir); len(profiles) > 0 {
		row(true, "profiles", plural(len(profiles), "subagent profile"))
	}

	mem := memory.Open(filepath.Dir(sessDir), cwd)
	if err := writable(mem.Root); err != nil {
		row(false, "memory", mem.Root+": "+err.Error())
	} else {
		entries := mem.Entries()
		scope := map[string]int{}
		for _, e := range entries {
			scope[e.Scope]++
		}
		detail := fmt.Sprintf("%s (%d project, %d global) in %s", plural(len(entries), "memory entry"), scope["project"], scope["global"], mem.Root)
		if cfg != nil && cfg.EmbeddingModel != "" {
			detail += " · semantic recall with " + cfg.EmbeddingModel
		} else {
			detail += " · lexical recall only (set embedding_model for semantic)"
		}
		row(true, "memory", detail)
	}

	var lc lsp.Config
	if cfg != nil {
		lc = cfg.LSP
	}
	if lc.Disabled {
		warn("lsp", "diagnostics disabled in the config")
		return
	}
	active := lc.Active()
	names := make([]string, 0, len(active))
	for n := range active {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		srv := active[n]
		if len(srv.Command) == 0 {
			continue
		}
		if path, err := exec.LookPath(srv.Command[0]); err == nil {
			row(true, "lsp "+n, path+" · "+strings.Join(srv.Extensions, " "))
		} else {
			warn("lsp "+n, srv.Command[0]+" not on PATH; "+strings.Join(srv.Extensions, " ")+" edits get no diagnostics")
		}
	}
}

// doctorLine prints one checkup row. A label with a name in it ("provider
// openrouter", "lsp typescript-language-server") is split so the column
// stays aligned and rows of a kind line up: the kind is the label, the
// name leads the detail.
func doctorLine(w io.Writer, mark, what, detail string) {
	if s, ok := w.(*checkSink); ok {
		s.checks = append(s.checks, doctorCheck{Status: strings.ToLower(strings.TrimSpace(mark)), Check: what, Detail: detail})
		return
	}
	const col = 12
	if kind, name, ok := strings.Cut(what, " "); ok {
		switch kind {
		case "provider", "route", "mcp", "lsp":
			what, detail = kind, name+" · "+detail
		}
	}
	lines := strings.Split(detail, "\n")
	fmt.Fprintf(w, "[%-4s] %-*s %s\n", mark, col, what, lines[0])
	for _, l := range lines[1:] {
		fmt.Fprintf(w, "%*s%s\n", col+8, "", strings.TrimLeft(l, " "))
	}
}

// egressBashReach says how far the egress policy would reach bash with
// this configuration's sandbox, the way /egress says it in a session.
func egressBashReach(cfg *config.Config) string {
	sb := &shell.Sandbox{}
	if v := os.Getenv("JANETCODE_SANDBOX_BACKEND"); v != "" {
		_ = sb.SetBackend(v)
	}
	profile := sandboxProfile(cfg.Sandbox, false)
	if pol := cfg.Managed; pol != nil && pol.Sandbox != "" {
		profile = pol.Sandbox
	}
	if profile != "" && sb.SetProfile(profile) == nil {
		_ = sb.Enable()
	}
	sb.SetEgressProxy(doctorProxy{})
	return sb.EgressNote()
}

// doctorProxy stands in for the egress proxy a session would start.
type doctorProxy struct{}

func (doctorProxy) Port() int                          { return 0 }
func (doctorProxy) ListenOn(ip string) (string, error) { return ip + ":0", nil }
func (doctorProxy) UnixSocket() (string, error)        { return "", nil }
