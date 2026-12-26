package webui

import (
	"context"
	"fmt"
	"github.com/xmonader/janetcode/internal/inspect"
	"github.com/xmonader/janetcode/internal/worktree"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/claudeimport"
	"github.com/xmonader/janetcode/internal/feature"
	"github.com/xmonader/janetcode/internal/managed"
	"github.com/xmonader/janetcode/internal/projectinit"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/slash"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/trust"
)

// webCommands are the shared slash commands this front-end implements. The
// page gets them with slash.Everyday's first, in its order, then the rest
// in this one. Name, help and the idle flag come from internal/slash;
// webArgs only narrows the argument shape where the web version accepts
// less than the terminal's.
var webCommands = []string{
	"/help", "/clear", "/recover", "/retry", "/compact", "/compact-fast", "/yolo", "/afk", "/auto", "/edits", "/sandbox", "/review", "/security-review", "/commit", "/pr", "/pr-comments", "/issue", "/loop",
	"/readonly", "/dryrun", "/plan", "/accept", "/verbose", "/undo", "/redo", "/changes", "/tour", "/checkpoints", "/diff", "/open", "/context",
	"/pause", "/status", "/stats", "/perf", "/usage", "/budget", "/todos", "/jobs", "/memory", "/remember", "/forget", "/skills", "/curator", "/init",
	"/pin", "/unpin", "/title", "/connect", "/model", "/routing", "/effort", "/context-window", "/fork", "/add-dir", "/admit", "/attach", "/btw", "/side", "/recap", "/copy", "/config", "/doctor",
	"/settle", "/resume", "/goal", "/why", "/trajectory", "/agents", "/cd", "/worktree", "/ssh", "/docker", "/reload",
	"/inspect", "/permissions", "/export", "/feedback", "/eval", "/proof", "/recipe", "/mcp", "/import-claude", "/team", "/personas", "/plugin", "/cua", "/trust", "/egress", "/share",
}

var webArgs = map[string]string{
	"/help":          "[topic]",
	"/undo":          "[preview | turn <n> [--files-only] | about <description> | apply [--force]]",
	"/accept":        "[<request> | approve | lock | unlock | command <cmd> | off]",
	"/diff":          "[path | comment <file:line> <text> | comments | drop <n> | send]",
	"/plan":          "[request | review | comment <line> <text> | changes | approve | off]",
	"/loop":          "[--isolated] [duration] [prompt|off]",
	"/skills":        "[off <name> | on <name>]",
	"/jobs":          "[kill n | stdin n <text>]",
	"/memory":        "[query | pending | approve <n|name|all> | reject <n|name|all> | expire <name> | why | auto [on|off] [project]]",
	"/remember":      "[-g] <fact>",
	"/permissions":   "[check <command>|why]",
	"/resume":        "[<n|id> [fork]]",
	"/eval":          "keep [name] [--check cmd]",
	"/import-claude": "[mcp|permissions|skills|agents ...] | apply <id>",
	"/mcp":           "[search <words> | add <name> <command|url> | add --from <repo> --yes | remove <name> --yes | enable <name> [connect|read|mutate|all] | disable <name> [capability] | tool <name> <tool> on|off]",
	"/doctor":        "[mcp|security [json]]",
}

var commandSpecs = func() []slash.Command {
	out := make([]slash.Command, 0, len(webCommands))
	for _, name := range webCommands {
		c, ok := slash.Lookup(name)
		if !ok {
			continue // TestDispatchCoversWebCommands reports it
		}
		if args, ok := webArgs[name]; ok {
			c.Args = args
		}
		c.Words = feature.Words(name)
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return slash.Order(out[i].Rank) < slash.Order(out[j].Rank) })
	return out
}()

func (s *server) commandsAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, commandSpecs)
}

// runBusy runs fn on its own goroutine with the session marked running,
// the way a turn or a recipe run is, for a command that works on the
// agent's history or undo stack and may take a while (a model call, the
// project's checks). Meanwhile a prompt is queued and an idle-only command
// refused, so fn never shares the agent with a turn — TellModelUndone and
// Compact both rewrite Messages, which a turn owns while it runs. esc
// cancels ctx. When fn returns, the first queued prompt starts.
func (s *server) runBusy(phase string, fn func(ctx context.Context)) {
	ctx, ok := s.begin(phase)
	if !ok {
		s.errf("%s waits for the turn to finish (esc cancels it)", phase)
		return
	}
	s.emitStatus()
	go func() {
		fn(ctx)
		next, nextCtx, _ := s.end(false)
		next, nextCtx = s.applyQueuedSettings(next, nextCtx)
		s.emitStatus()
		if next != "" {
			s.runTurn(nextCtx, next)
		}
	}()
}

// webHandler runs one command with arg, the line after its name, trimmed.
// When done is true, err is runCommand's answer as it stands; otherwise the
// status is re-sent and runCommand returns nil.
type webHandler func(s *server, arg string) (done bool, err error)

// webDispatch maps every name runCommand answers to, aliases included, to
// its handler. TestDispatchCoversWebCommands checks it against webCommands.
var webDispatch = map[string]webHandler{
	"/help": func(s *server, arg string) (bool, error) {
		s.help(arg)
		return false, nil
	},
	"/clear": (*server).cmdClear, "/new": (*server).cmdClear,
	"/yolo":    (*server).cmdYolo,
	"/afk":     (*server).cmdAfk,
	"/routing": (*server).cmdRouting,
	"/auto":    (*server).cmdAuto,
	"/sandbox": func(s *server, arg string) (bool, error) {
		s.sandbox(arg)
		return false, nil
	},
	"/review": func(s *server, arg string) (bool, error) {
		s.review(arg)
		return false, nil
	},
	"/security-review": func(s *server, arg string) (bool, error) {
		s.securityReview(arg)
		return false, nil
	},
	"/pr-comments": func(s *server, arg string) (bool, error) {
		s.gitCommand("/pr-comments", arg)
		return false, nil
	},
	"/issue": func(s *server, arg string) (bool, error) {
		s.gitCommand("/issue", arg)
		return false, nil
	},
	"/loop": func(s *server, arg string) (bool, error) {
		s.loop(arg)
		return false, nil
	},
	"/share":    func(s *server, arg string) (bool, error) { return s.cmdShare(arg) },
	"/edits":    (*server).cmdEdits,
	"/readonly": (*server).cmdReadonly,
	"/dryrun": func(s *server, arg string) (bool, error) {
		ag := s.opts.Agent
		if first, _, _ := strings.Cut(strings.TrimSpace(arg), " "); strings.EqualFold(first, "apply") {
			s.runBusy("applying the dry-run preview", func(ctx context.Context) {
				s.showResult(ag.DryRunCommand(ctx, arg))
			})
			return false, nil
		}
		s.showResult(ag.DryRunCommand(s.life, arg))
		s.emitStatus()
		return false, nil
	},
	"/plan": func(s *server, arg string) (bool, error) {
		s.plan(arg)
		return false, nil
	},
	"/accept": func(s *server, arg string) (bool, error) {
		s.accept(arg)
		return false, nil
	},
	"/verbose":      (*server).cmdVerbose,
	"/recover":      (*server).cmdRecover,
	"/retry":        (*server).cmdRetry,
	"/compact":      (*server).cmdCompact,
	"/compact-fast": (*server).cmdCompactFast, "/compress-fast": (*server).cmdCompactFast,
	"/undo":        (*server).cmdUndo,
	"/redo":        (*server).cmdRedo,
	"/resume":      (*server).cmdResume,
	"/checkpoints": (*server).cmdCheckpoints,
	"/changes": func(s *server, arg string) (bool, error) {
		s.sheet("changes", s.changesText(arg))
		return false, nil
	},
	"/tour": func(s *server, arg string) (bool, error) {
		s.sheet("tour", s.opts.Agent.TourText(s.life, arg, s.cwd()))
		return false, nil
	},
	"/diff": func(s *server, arg string) (bool, error) {
		if agent.DiffCommentVerb(strings.Fields(arg)) {
			s.diffReview(arg)
			return false, nil
		}
		// The full-screen viewer is the terminal's; the sheet is what this
		// front-end has, and it only compares with HEAD.
		if f := strings.Fields(arg); len(f) > 0 && f[0] == "view" {
			if len(f) > 1 {
				s.errf("/diff view <base> is in the terminal only; /diff shows the changes against HEAD (/diff ./view shows a file of that name)")
				return false, nil
			}
			arg = ""
		}
		s.diffSheetEntry(arg)
		return false, nil
	},
	"/open": func(s *server, arg string) (bool, error) {
		s.sheet("open", s.openText(arg))
		return false, nil
	},
	"/context": func(s *server, arg string) (bool, error) {
		s.sheet("context", s.contextText())
		return false, nil
	},
	"/status": func(s *server, arg string) (bool, error) {
		s.sheet("status", s.opts.Agent.EvidenceReport().Text())
		return false, nil
	},
	"/stats": func(s *server, arg string) (bool, error) {
		s.sheet("stats", s.statsText())
		return false, nil
	},
	"/perf": func(s *server, arg string) (bool, error) {
		s.card("perf", s.perfCard())
		return false, nil
	},
	"/usage": func(s *server, arg string) (bool, error) {
		s.card("usage", s.usageCard())
		s.quotaSheet()
		return false, nil
	},
	"/context-window": func(s *server, arg string) (bool, error) {
		if s.opts.Agent != nil {
			s.showResult(s.opts.Agent.ContextWindowCommand(arg))
		}
		return false, nil
	},
	"/effort": func(s *server, arg string) (bool, error) {
		s.effort(arg)
		return false, nil
	},
	"/budget": func(s *server, arg string) (bool, error) {
		s.budget(arg)
		return false, nil
	},
	"/todos": func(s *server, arg string) (bool, error) {
		s.sheet("todos", s.todosText())
		return false, nil
	},
	"/jobs": func(s *server, arg string) (bool, error) {
		s.jobs(arg)
		return false, nil
	},
	"/memory": func(s *server, arg string) (bool, error) {
		s.memory("/memory", arg)
		return false, nil
	},
	"/remember": func(s *server, arg string) (bool, error) {
		s.memory("/remember", arg)
		return false, nil
	},
	"/forget": func(s *server, arg string) (bool, error) {
		s.memory("/forget", arg)
		return false, nil
	},
	"/skills": func(s *server, arg string) (bool, error) {
		if arg != "" {
			s.switchSkill(arg)
			return false, nil
		}
		s.sheet("skills", s.skillsText())
		return false, nil
	},
	"/curator": func(s *server, arg string) (bool, error) {
		s.curator(arg)
		return false, nil
	},
	"/init": func(s *server, arg string) (bool, error) {
		s.showResult(projectinit.Run(s.opts.Cwd, strings.EqualFold(strings.TrimSpace(arg), "force")))
		return false, nil
	},
	"/pin": func(s *server, arg string) (bool, error) {
		s.pin(arg)
		return false, nil
	},
	"/unpin": (*server).cmdUnpin,
	"/title": (*server).cmdTitle,
	"/inspect": func(s *server, arg string) (bool, error) {
		s.inspect(arg)
		return false, nil
	},
	"/connect": func(s *server, arg string) (bool, error) {
		s.emit(envelope{Type: "connect"})
		return false, nil
	},
	"/model": func(s *server, arg string) (bool, error) {
		s.model(arg)
		return false, nil
	},
	"/fork": (*server).cmdFork,
	"/add-dir": func(s *server, arg string) (bool, error) {
		s.addDir(arg)
		return false, nil
	},
	"/admit": func(s *server, arg string) (bool, error) {
		s.admit(arg, false)
		return false, nil
	},
	"/attach": func(s *server, arg string) (bool, error) {
		s.admit(arg, true)
		return false, nil
	},
	"/side": func(s *server, arg string) (bool, error) {
		s.errf("side conversations are in the terminal only; here, /btw <question> asks one side question")
		return false, nil
	},
	"/btw": func(s *server, arg string) (bool, error) {
		s.btw(arg)
		return false, nil
	},
	"/recap": func(s *server, arg string) (bool, error) {
		s.recap()
		return false, nil
	},
	"/copy": func(s *server, arg string) (bool, error) {
		s.copyLast()
		return false, nil
	},
	"/config": func(s *server, arg string) (bool, error) {
		s.configKV(arg)
		return false, nil
	},
	"/doctor": func(s *server, arg string) (bool, error) {
		if req, ok := inspect.DoctorSubject(arg); ok {
			s.inspect(req)
			return false, nil
		}
		s.doctor()
		return false, nil
	},
	"/settle": (*server).cmdSettle,
	"/pause":  (*server).cmdPause,
	"/goal": func(s *server, arg string) (bool, error) {
		s.goal(arg)
		return false, nil
	},
	"/why": (*server).cmdWhy,
	"/trajectory": func(s *server, arg string) (bool, error) {
		s.trajectory(arg)
		return false, nil
	},
	"/agents": func(s *server, arg string) (bool, error) {
		s.agents(arg)
		return false, nil
	},
	"/worktree": func(s *server, arg string) (bool, error) {
		// Off the HTTP goroutine through runBusy: setup and teardown run
		// project commands that can take minutes, prompts typed meanwhile
		// queue, and esc cancels ctx. Progress updates the status phase.
		var store trust.Store
		if s.opts.MCP != nil {
			store = s.opts.MCP.Trust
		} else if s.opts.TrustGate != nil {
			store = s.opts.TrustGate.Store
		}
		s.runBusy("worktree: "+arg, func(ctx context.Context) {
			r := worktree.CommandWith(ctx, s.cwd(), arg, worktree.CommandOpts{
				Store: store,
				Gate:  s.opts.TrustGate,
				Progress: func(line string) {
					s.mu.Lock()
					s.setPhaseLocked(textfmt.TruncateTo(line, 80))
					s.mu.Unlock()
					s.emitStatus()
				},
			})
			switch {
			case r.Err != nil:
				s.errf("%v", r.Err)
			case r.Enter != "":
				s.notice(r.Text)
				s.cd(r.Enter)
			default:
				s.sheet("worktree", r.Text)
			}
		})
		return true, nil
	},
	"/cd": func(s *server, arg string) (bool, error) {
		s.cd(arg)
		return false, nil
	},
	"/ssh": func(s *server, arg string) (bool, error) {
		s.retarget("ssh", arg, tool.DialSSH)
		return false, nil
	},
	"/docker": func(s *server, arg string) (bool, error) {
		s.retarget("docker", arg, tool.DialDocker)
		return false, nil
	},
	"/import-claude": func(s *server, arg string) (bool, error) {
		home, _ := os.UserHomeDir()
		s.showResult(claudeimport.Exec(claudeimport.Env{Home: home, Cwd: s.cwd(), ConfigPath: s.opts.ConfigPath, ConfigDir: s.opts.ConfigDir}, arg), nil)
		return false, nil
	},
	"/team": func(s *server, arg string) (bool, error) {
		s.team(arg)
		return false, nil
	},
	"/personas": func(s *server, arg string) (bool, error) {
		s.sheet("personas", agent.PersonaReport(s.opts.Agent))
		return false, nil
	},
	"/reload": (*server).cmdReload,
	"/permissions": func(s *server, arg string) (bool, error) {
		// check <command> answers what the rules would decide, as in the
		// terminal; anything else shows the summary.
		if strings.TrimSpace(arg) == "why" {
			s.notice(s.opts.Agent.WhyLastAsk())
			return false, nil
		}
		if f := strings.Fields(arg); len(f) >= 2 && f[0] == "check" {
			s.notice(s.opts.Agent.PermissionCheck(f[1:]))
			return false, nil
		}
		s.sheet("permissions", s.permissionsText())
		return false, nil
	},
	"/export": func(s *server, arg string) (bool, error) {
		s.export(arg)
		return false, nil
	},
	"/eval": func(s *server, arg string) (bool, error) {
		s.evalKeep(arg)
		return false, nil
	},
	"/commit": func(s *server, arg string) (bool, error) {
		s.runBusy("committing", func(ctx context.Context) {
			s.showResult(s.opts.Agent.CommitCommand(ctx, s.cwd(), arg))
		})
		return false, nil
	},
	"/pr": func(s *server, arg string) (bool, error) {
		s.runBusy("opening the pull request", func(ctx context.Context) {
			s.showResult(s.opts.Agent.PRCommand(ctx, s.cwd(), arg))
		})
		return false, nil
	},
	"/proof": func(s *server, arg string) (bool, error) {
		s.proofCommand(arg)
		return false, nil
	},
	"/recipe": func(s *server, arg string) (bool, error) {
		s.recipeCommand(arg)
		return false, nil
	},
	"/mcp": func(s *server, arg string) (bool, error) {
		s.mcpCommand(arg)
		return false, nil
	},
	"/plugin": func(s *server, arg string) (bool, error) {
		s.pluginCommand(strings.Fields(arg))
		return false, nil
	},
	"/cua": (*server).cmdCua,
	"/egress": func(s *server, arg string) (bool, error) {
		s.sheet("egress", s.opts.Agent.EgressSummary())
		return false, nil
	},
	"/trust": func(s *server, arg string) (bool, error) {
		s.trustCommand(arg)
		return false, nil
	},
	"/feedback": func(s *server, arg string) (bool, error) {
		s.notice("recorded " + arg + " (not sent to the model)")
		return false, nil
	},
}

// boundarySettings are the commands that change how the next turns run
// (the effort, the routing, the context window, config keys, the
// directories and sandbox the tools see). Sent while a turn runs they wait
// in the prompt queue and apply when it ends, in the order they came, so
// no turn runs half under one setting and half under another. The
// permission switches (/yolo, /auto, /edits, /readonly, /afk) are not here:
// they take effect at once, because stopping or loosening a running turn
// is what they are for.
var boundarySettings = map[string]bool{
	"/effort": true, "/routing": true, "/context-window": true, "/config": true,
	"/add-dir": true, "/sandbox": true, "/dryrun": true,
}

// settingMark starts a queue entry that is a setting, not a prompt. A
// prompt cannot start with it: submitPlain refuses one.
const settingMark = "\x00setting:"

// dispatchTable is webDispatch, set in init: the turn code that applies
// queued settings would otherwise make an initialization cycle with the
// commands that start turns.
var dispatchTable func() map[string]webHandler

func init() { dispatchTable = func() map[string]webHandler { return webDispatch } }

// applyQueuedSettings applies the settings at the head of the queue and
// hands back the first prompt behind them, with the context its turn runs
// on: what end returned, minus the settings that were waiting.
func (s *server) applyQueuedSettings(next string, nextCtx context.Context) (string, context.Context) {
	for strings.HasPrefix(next, settingMark) {
		text := strings.TrimPrefix(next, settingMark)
		fields := strings.Fields(text)
		if h, ok := dispatchTable()[fields[0]]; ok {
			if _, err := h(s, strings.TrimSpace(strings.TrimPrefix(text, fields[0]))); err != nil {
				s.errf("%s: %v", fields[0], err)
			}
		}
		next, nextCtx, _ = s.end(false)
	}
	return next, nextCtx
}

// cacheNotice says, between turns, that the next message will re-send the
// conversation uncached (see agent.CacheNotice).
func (s *server) cacheNotice() {
	if s.opts.Agent == nil {
		return
	}
	if line := s.opts.Agent.CacheNotice(time.Now()); line != "" {
		s.notice(line)
	}
}

// commandCacheNotice is cacheNotice after a command that left the session
// idle: a /model, /effort or /connect.
func (s *server) commandCacheNotice() {
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		s.cacheNotice()
	}
}

func (s *server) runCommand(text string) error {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return fmt.Errorf("empty command")
	}
	name, arg := fields[0], strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	// The idle-only check is on the canonical name: /new is /clear, and
	// matching only the table names let every alias straight past it.
	canon := slash.Canonical(name)
	if canon == "/model" || canon == "/effort" || canon == "/connect" {
		defer s.commandCacheNotice()
	}
	for _, c := range commandSpecs {
		if c.Name == canon && c.Idle && running {
			return fmt.Errorf("%s waits for the turn to finish (esc cancels it)", name)
		}
	}
	if boundarySettings[canon] {
		// Settle with the turn boundary: under the same lock submitPlain
		// queues a prompt with, so a turn ending now cannot strand it.
		s.mu.Lock()
		if s.running {
			s.enqueueLocked(settingMark + text)
			n := len(s.queued)
			s.mu.Unlock()
			s.notice(fmt.Sprintf("queued %d · %s applies when this turn ends", n, name))
			s.emitStatus()
			return nil
		}
		s.mu.Unlock()
	}
	h, ok := webDispatch[name]
	if !ok {
		names := make([]string, 0, len(webDispatch))
		for n := range webDispatch {
			names = append(names, n)
		}
		sort.Strings(names) // Nearest keeps the first of equal scores
		if near := textfmt.Nearest(name, names); near != "" {
			s.errf("unknown command %s · did you mean %s?", name, near)
		} else {
			s.errf("unknown command %s (/help lists them)", name)
		}
		s.emitStatus()
		return nil
	}
	if done, err := h(s, arg); done {
		return err
	}
	s.emitStatus()
	return nil
}

func (s *server) cmdClear(arg string) (bool, error) {
	return true, s.startNewSession()
}

func (s *server) cmdYolo(arg string) (bool, error) {
	ag := s.opts.Agent
	if !ag.Settings().AutoApprove {
		if err := ag.ModeRefusal(managed.ModeYolo); err != nil {
			return false, err
		}
	}
	var on bool
	ag.UpdateSettings(func(st *agent.Settings) {
		st.AutoApprove = !st.AutoApprove
		if on = st.AutoApprove; on {
			st.AutoMode = false
		}
	})
	s.noteOnOff("auto-approve", on, "every tool runs without asking")
	return false, nil
}

// cmdAfk is the web twin of the terminal's /afk (agent.SetAway).
func (s *server) cmdAfk(arg string) (bool, error) {
	ag := s.opts.Agent
	on := !ag.Away()
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "on":
		on = true
	case "off":
		on = false
	}
	notes, err := ag.SetAway(on)
	if err != nil {
		return false, err
	}
	s.noteOnOff("away", on, "tools run without asking and the model's questions get an assumption; /afk again to return")
	if txt := agent.FormatAwayNotes(notes); txt != "" {
		s.notice(txt)
	}
	return false, nil
}

// cmdRouting is the web twin of the terminal's /routing: it vetoes the
// step router for the rest of the session, so every model call goes to
// the session's own model whatever route_cheap names.
func (s *server) cmdRouting(arg string) (bool, error) {
	veto := s.opts.Agent.ToggleOff("routing")
	s.noteOnOff("step routing", !veto, "every call goes to the session's own model; /routing again re-enables it")
	return false, nil
}

func (s *server) cmdAuto(arg string) (bool, error) {
	ag := s.opts.Agent
	if !ag.Settings().AutoMode {
		if err := ag.ModeRefusal(managed.ModeAuto); err != nil {
			return false, err
		}
	}
	var on bool
	ag.UpdateSettings(func(st *agent.Settings) {
		st.AutoMode = !st.AutoMode
		if on = st.AutoMode; on {
			st.AutoApprove = false
		}
	})
	if on {
		ag.SetPlanMode(false)
	}
	s.noteOnOff("auto mode", on, "in-workspace edits and known-safe reads run, other commands ask")
	return false, nil
}

func (s *server) cmdEdits(arg string) (bool, error) {
	ag := s.opts.Agent
	if !ag.Settings().AutoEdits {
		if err := ag.ModeRefusal(managed.ModeEdits); err != nil {
			return false, err
		}
	}
	var on bool
	ag.UpdateSettings(func(st *agent.Settings) { st.AutoEdits = !st.AutoEdits; on = st.AutoEdits })
	s.noteOnOff("auto-accept edits", on, "file changes go through, commands still ask")
	return false, nil
}

func (s *server) cmdReadonly(arg string) (bool, error) {
	ag := s.opts.Agent
	var on bool
	ag.UpdateSettings(func(st *agent.Settings) { st.ReadOnly = !st.ReadOnly; on = st.ReadOnly })
	s.noteOnOff("read-only", on, "the model can inspect but change nothing")
	return false, nil
}

func (s *server) cmdVerbose(arg string) (bool, error) {
	s.mu.Lock()
	s.verbose = !s.verbose
	v := s.verbose
	s.mu.Unlock()
	s.noteOnOff("verbose tool output", v, "every tool result is shown whole")
	return false, nil
}

// cmdRecover carries on the turn the session died in, as a turn the user
// started: same Stop, same verdict (docs/notes/durable-turns.md).
func (s *server) cmdRecover(arg string) (bool, error) {
	ag := s.opts.Agent
	if ag.Interrupted() == nil {
		s.notice("nothing to recover: the last turn ended")
		return true, nil
	}
	ctx, ok := s.begin("thinking")
	if !ok {
		s.errf("/recover waits for the turn to finish (esc cancels it)")
		return true, nil
	}
	s.cancelLimit()
	s.statusSet("")
	s.add(entry{Kind: "thinking"})
	s.emitStatus()
	go func() {
		s.finish(ag.ContinueInterrupted(ctx, s.apply))
	}()
	return false, nil
}

// cmdRetry carries on the last turn, which failed or was cancelled (see
// agent.Retry), as a turn the user started.
func (s *server) cmdRetry(arg string) (bool, error) {
	ag := s.opts.Agent
	if err := ag.Retryable(); err != nil {
		s.notice(err.Error())
		return true, nil
	}
	ctx, ok := s.begin("thinking")
	if !ok {
		s.errf("/retry waits for the turn to finish (esc cancels it)")
		return true, nil
	}
	s.cancelLimit()
	s.statusSet("")
	s.add(entry{Kind: "thinking"})
	s.emitStatus()
	go func() {
		s.finish(ag.Retry(ctx, s.apply))
	}()
	return false, nil
}

// noteInterrupted tells the page, when a session is opened, that its last
// turn died and how to carry it on.
func (s *server) noteInterrupted() {
	if s.opts.Agent == nil {
		return
	}
	if n := s.opts.Agent.InterruptedNotice("/recover"); n != "" {
		s.notice(n)
	}
}

func (s *server) cmdCompact(arg string) (bool, error) {
	ag := s.opts.Agent
	s.runBusy("compacting context", func(ctx context.Context) {
		if arg == "" {
			_ = ag.CompactManual(ctx, s.apply)
			return
		}
		// Asked for something in particular: a failure to do it is said.
		if err := ag.FocusCompact(ctx, arg, s.apply); err != nil && ctx.Err() == nil {
			s.errf("%v", err)
		}
	})
	return false, nil
}

func (s *server) cmdCompactFast(arg string) (bool, error) {
	ag := s.opts.Agent
	s.runBusy("pruning context", func(ctx context.Context) { _ = ag.CompactFast(ctx, s.apply) })
	return false, nil
}

// checkpointRow is one restore point as the checkpoints card draws it:
// newest first, each with a button that previews /undo turn <n>.
type checkpointRow struct {
	ID       string   `json:"id"`
	Turn     int      `json:"turn"`
	What     string   `json:"what"`
	Coverage string   `json:"coverage"`
	Complete bool     `json:"complete"`
	Gaps     []string `json:"gaps,omitempty"`
}

// cmdCheckpoints is /checkpoints: the restore points as a card to pick
// from, the web's counterpart of the terminal's picker. Preview runs
// /undo turn <n>, which shows what restoring would do; Apply carries out
// the last preview (/undo apply), as in the terminal.
//
// With an argument it is diff, export or commit (see agent.CheckpointCommand),
// the same as in the terminal; the card's buttons run those.
func (s *server) cmdCheckpoints(arg string) (bool, error) {
	if strings.TrimSpace(arg) != "" {
		s.runBusy("checkpoints", func(ctx context.Context) {
			s.showResult(s.opts.Agent.CheckpointCommand(ctx, s.cwd(), arg))
		})
		return false, nil
	}
	list := s.opts.Agent.CheckpointList()
	if len(list) == 0 {
		s.notice("no checkpoints yet: one is taken before the first change of every turn that changes something")
		return false, nil
	}
	root := s.cwd()
	rows := make([]checkpointRow, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		c := list[i]
		what := fmt.Sprintf("turn %d · %s ago", c.Turn, textfmt.Age(time.Since(c.When)))
		if c.Intent != "" {
			what += " · " + textfmt.Clip(c.Intent, 60)
		}
		rows = append(rows, checkpointRow{ID: c.ID, Turn: c.Turn, What: what, Coverage: c.Coverage(root), Complete: c.Complete, Gaps: c.Gaps})
	}
	s.card("checkpoints", rows)
	return false, nil
}

// cmdResume is /resume: with no argument it lists this directory's
// sessions (the sessions rail shows the same); /resume <id|n> opens one,
// and /resume <id|n> fork continues in a copy of it, the way on when
// another janetcode holds its lease. n counts the listing, as in the
// terminal.
func (s *server) cmdResume(arg string) (bool, error) {
	arg, fork := strings.CutSuffix(strings.TrimSpace(arg), " fork")
	arg = strings.TrimSpace(arg)
	dir, err := session.Dir()
	if err != nil {
		return true, err
	}
	var others []session.Info
	if infos, err := session.List(dir, s.cwd()); err == nil {
		for _, in := range infos {
			if (s.sess() == nil || in.Meta.ID != s.sess().Meta.ID) && in.Messages > 0 {
				others = append(others, in)
			}
		}
	}
	if arg == "" {
		var sb strings.Builder
		for i, in := range others {
			fmt.Fprintf(&sb, "%2d  %s  %s (%d messages)\n", i+1, in.Meta.ID, in.Meta.Title, in.Messages)
		}
		if sb.Len() == 0 {
			sb.WriteString("no other sessions in this directory\n")
		}
		sb.WriteString("\n/resume <n|id> opens one · /resume <n|id> fork continues in a copy")
		s.sheet("sessions", sb.String())
		return false, nil
	}
	id := arg
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(others) {
			s.errf("no session numbered %d (see /resume)", n)
			return true, nil
		}
		id = others[n-1].Meta.ID
	}
	opened, _, err := s.openSession(id, fork)
	if err != nil {
		s.errf("resume %s: %v", id, err)
		return true, nil
	}
	if fork {
		s.notice(fmt.Sprintf("resumed a copy of %s as %s", id, opened))
	}
	return false, nil
}

func (s *server) cmdUndo(arg string) (bool, error) {
	ag := s.opts.Agent
	// One shared parser (agent.ParseUndoArgs) decides what "/undo
	// ..." means, so the terminal and the web UI agree; the web UI
	// just does not expose "/undo n" as its own command (webArgs
	// narrows it out), so ua.N falls through to a bare undo below,
	// same as an unrecognized argument always has.
	ua, perr := agent.ParseUndoArgs(arg)
	if perr != nil {
		s.errf("%v", perr)
		return true, nil
	}
	switch {
	case ua.Preview:
		list, err := ag.UndoPreview(s.life)
		if err != nil {
			s.errf("undo: %v", err)
			return true, nil
		}
		s.sheet("undo preview", strings.Join(list, "\n"))
		return true, nil
	case ua.About:
		if ua.Description == "" {
			s.errf("%v", agent.ErrUndoAboutUsage)
			return true, nil
		}
		s.runBusy("matching changes", func(ctx context.Context) {
			s.showResult(ag.UndoAbout(ctx, s.cwd(), ua.Description))
		})
		return true, nil
	case ua.Turn != 0:
		s.runBusy("listing what a restore would change", func(ctx context.Context) {
			s.showResult(ag.UndoToTurn(ctx, s.cwd(), ua.Turn, ua.FilesOnly))
		})
		return true, nil
	case ua.Apply:
		s.runBusy("applying undo", func(ctx context.Context) {
			rep, res, err := ag.UndoApply(ctx, ua.Force)
			s.showResult(res, err)
			if err == nil {
				ag.TellModelUndone(rep)
			}
		})
		return true, nil
	}
	done, err := ag.Undo(s.life)
	if err != nil {
		s.errf("undo: %v", err)
		return true, nil
	}
	s.notice("↶ " + strings.Join(done, ", "))
	return false, nil
}

func (s *server) cmdRedo(arg string) (bool, error) {
	ag := s.opts.Agent
	done, err := ag.Redo(s.life)
	if err != nil {
		s.errf("redo: %v", err)
		return true, nil
	}
	s.notice("↷ " + strings.Join(done, ", "))
	return false, nil
}

func (s *server) cmdUnpin(arg string) (bool, error) {
	ag := s.opts.Agent
	n, err := strconv.Atoi(arg)
	if err != nil || !ag.Unpin(n) {
		s.errf("no pin %s; /pin lists them", arg)
		return true, nil
	}
	s.notice("unpinned")
	return false, nil
}

func (s *server) cmdTitle(arg string) (bool, error) {
	if arg == "" || s.sess() == nil {
		s.errf("usage: /title <text>")
		return true, nil
	}
	if err := s.sess().SetTitle(arg); err != nil {
		s.errf("title: %v", err)
		return true, nil
	}
	s.notice("titled: " + arg)
	s.emit(envelope{Type: "hello", Hello: ptr(s.hello())})
	return false, nil
}

func (s *server) cmdFork(arg string) (bool, error) {
	if err := s.fork(arg); err != nil {
		s.errf("fork: %v", err)
		return true, nil
	}
	return false, nil
}

func (s *server) cmdSettle(arg string) (bool, error) {
	if s.sess() == nil {
		s.errf("no session to settle")
		return true, nil
	}
	settled, err := s.sess().ToggleSettled()
	if err != nil {
		s.errf("settle: %v", err)
		return true, nil
	}
	if settled {
		s.notice("session settled: it lists after the active ones in the sidebar until something happens in it")
	} else {
		s.notice("session active again")
	}
	return false, nil
}

func (s *server) cmdWhy(arg string) (bool, error) {
	n := 1
	if arg != "" {
		v, err := strconv.Atoi(arg)
		if err != nil || v < 1 {
			s.errf("usage: /why [n] · n counts back from the most recent")
			return true, nil
		}
		n = v
	}
	if s.sess() == nil {
		s.errf("no session")
		return true, nil
	}
	s.sheet("why", agent.WhyLast(s.sess().Events(), n))
	return false, nil
}

func (s *server) cmdReload(arg string) (bool, error) {
	ag := s.opts.Agent
	ag.RefreshExtra()
	s.notice("memory and skill indexes will be rebuilt for the next call (one cache miss); they also refresh at compaction")
	return false, nil
}
