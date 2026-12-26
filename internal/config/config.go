// Package config loads janetcode settings from the config file, environment
// and command-line overrides, in that order of increasing precedence.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/xmonader/janetcode/internal/delegate"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/xmonader/janetcode/internal/egress"
	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/jev"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/lsp"
	"github.com/xmonader/janetcode/internal/managed"
	"github.com/xmonader/janetcode/internal/mcp"
	"github.com/xmonader/janetcode/internal/netcfg"
	"github.com/xmonader/janetcode/internal/perm"
	"github.com/xmonader/janetcode/internal/persona"
	"github.com/xmonader/janetcode/internal/shell"
	"github.com/xmonader/janetcode/internal/spend"
	"github.com/xmonader/janetcode/internal/statusline"
	"github.com/xmonader/janetcode/internal/theme"
	"github.com/xmonader/janetcode/internal/weburl"
	"github.com/xmonader/janetcode/internal/xdg"
)

// ProviderConfig is the legacy "anthropic"/"openai" section; it is folded
// into Providers on load.
type ProviderConfig struct {
	APIKey  string `json:"api_key,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}

// Config is the resolved configuration.
type Config struct {
	// RatesTable prices models the file does not list, from LiteLLM's
	// public table (internal/rates); set by main, never read from the file.
	RatesTable interface{ PriceFor(string) *llm.Price } `json:"-"`

	// Notes are things load decided on the user's behalf and should say
	// so: a provider switched because the configured one had no key.
	Notes []string `json:"-"`

	// Managed is the administrator's managed policy (see package
	// managed), nil when there is none. load has already applied its
	// settings; /config, --set and the mode switches consult it for what
	// they may not change.
	Managed *managed.Policy `json:"-"`

	Provider  string `json:"provider"`
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	Effort    string `json:"effort,omitempty"`
	Thinking  *bool  `json:"thinking,omitempty"`
	// Intent asks the model for a one-line reason on every tool call. It
	// buys a label the user sees, a record that survives compaction and a
	// readable narrative of the session — and it was measured at 21% more
	// context and 25% more output, with the pass rate unchanged. That is
	// too much to spend by default on a benefit nothing has measured, so
	// it is off; turn it on if the narrative is worth it to you.
	Intent *bool `json:"intent,omitempty"`
	// LeanTools defers the search tools (list_dir, glob, grep, repo_map)
	// behind tool_search, leaving read/write/edit/bash in the prefix.
	// On fan-out work this is 23% less context for an unchanged pass rate,
	// replicated on two models over 234 runs; on a large corpus it is
	// indistinguishable either way. Better or neutral everywhere measured,
	// so it is on — and the tools are deferred rather than removed, so the
	// worst case is one tool_search call to get them back.
	LeanTools_ *bool `json:"lean_tools,omitempty"`
	// PatchModels are extra model-id globs (path.Match, case-insensitive)
	// that are offered apply_patch besides the built-in families
	// (see tool.PatchModel).
	PatchModels []string `json:"patch_models,omitempty"`
	// ReasoningReplay sends the model's earlier reasoning back on
	// OpenAI-compatible providers. Off by default: it cost 29-63% more input
	// for the same passes. A provider that rejects a tool-call turn without
	// its reasoning switches it on for itself.
	ReasoningReplay bool `json:"reasoning_replay,omitempty"`
	// SpecReview sends a headless turn that changed files back once with
	// "read the task again before you finish". Off by default: in effbench
	// an-ds/an-kimi/an-ink it took 13-17% of model steps and switching it
	// off cost no passes (DeepSeek 22/24 vs 24/24, Kimi 24/24 vs 22/24).
	SpecReview bool `json:"spec_review,omitempty"`
	// PlanCheck notes names a plan mentions that the repo neither defines
	// nor uses. Off by default: it mostly flagged names the plan was about
	// to create, and off it saved ~21% input for the same passes.
	PlanCheck bool `json:"plan_check,omitempty"`
	// ReplayModels are extra model-id globs (path.Match, case-insensitive)
	// that replay reasoning by default besides the built-in families
	// (see agent.ReplayModel).
	ReplayModels []string `json:"replay_models,omitempty"`
	// CompactionPolicies override compaction for models by id glob
	// (path.Match, case-insensitive; the most specific glob wins). There
	// are no built-in entries: a model not matched compacts as before.
	CompactionPolicies map[string]CompactionPolicy `json:"compaction_policies,omitempty"`
	// TurnNoteModels are model-id globs that get a note on each user
	// message saying a reply without a tool call ends the turn. Off by
	// default; the effect is model-dependent and needs an A/B.
	TurnNoteModels []string `json:"turn_note_models,omitempty"`
	// BatchNoteModels are model-id globs that get one system-prompt line
	// asking for every known tool call in one response. Off by default.
	BatchNoteModels []string `json:"batch_note_models,omitempty"`
	// ReasoningReplayChars caps each reasoning block replayed to an
	// OpenAI-compatible provider at this many characters, keeping the tail.
	// Zero is unlimited. Cache-safe: the cut is fixed per message.
	ReasoningReplayChars int `json:"reasoning_replay_chars,omitempty"`
	// ReasoningReplayLast replays reasoning only on the last N assistant
	// messages. Zero is all of them. Breaks the cache from the oldest
	// still-replayed message onward, one message per call.
	ReasoningReplayLast int `json:"reasoning_replay_last,omitempty"`
	// ReasoningCeilingChars is the most reasoning one reply may stream
	// before it is cut as a runaway and retried once. Zero is the default
	// (100000); negative turns the ceiling off.
	ReasoningCeilingChars int `json:"reasoning_ceiling_chars,omitempty"`
	// ShowThinking renders the model's reasoning. Turning it off asks the
	// provider to omit the text while still returning the signature that
	// keeps multi-turn reasoning valid, which lowers time to first visible
	// token. Default true, because the terminal does show it.
	ShowThinking  *bool `json:"show_thinking,omitempty"`
	AutoApprove   bool  `json:"auto_approve"`
	MaxIterations int   `json:"max_iterations"`
	// CompactAt is the estimated token count that triggers compaction;
	// 0 means the default, negative disables.
	CompactAt int `json:"compact_at,omitempty"`
	// Theme selects the palette: auto (detect the terminal background),
	// dark, light, or the name of a builtin or user theme. See the themes
	// package for the builtins.
	Theme string `json:"theme,omitempty"`
	// FavoriteModels are the models the favorite key cycles through, each
	// written "provider model" (see FavoriteRef). /model fav and the
	// model picker's * edit it.
	FavoriteModels []string `json:"favorite_models,omitempty"`
	// DisabledSkills names skills that are turned off: left out of the
	// prompt's skill list and never attached on their own. /skills off and
	// /skills on edit it.
	DisabledSkills []string `json:"disabled_skills,omitempty"`
	// CAFile is a PEM file of extra certificate authorities every
	// outbound HTTPS connection trusts beside the system's (a
	// TLS-intercepting proxy, a private gateway). JANETCODE_CA_FILE adds
	// one from the environment. See netcfg.
	CAFile string `json:"ca_file,omitempty"`
	// Themes are user-defined palettes by name, each a role→colour map with
	// an optional base to inherit from. They override or add to the
	// builtins and are validated on load (a bad colour or an unknown role
	// is ErrBadConfig). ThemeSet is the resolved, validated collection of
	// builtins plus these plus any <cfgDir>/themes/<name>.json files; it is
	// built by load, never read from the file.
	Themes   map[string]json.RawMessage `json:"themes,omitempty"`
	ThemeSet *theme.Set                 `json:"-"`
	// Providers are the backends by name; Provider selects one. Presets
	// (see Presets) can be referred to by name without a base_url.
	Providers map[string]Provider `json:"providers,omitempty"`
	Anthropic ProviderConfig      `json:"anthropic,omitempty"`
	OpenAI    ProviderConfig      `json:"openai,omitempty"`
	// Prices per million tokens by model name, used to estimate spend when
	// the provider does not report it. A key may be a prefix ("claude-opus").
	Prices map[string]llm.Price `json:"prices,omitempty"`
	// Models holds what /connect learned about models: context window,
	// output limit and prices. A key may be a prefix like Prices.
	Models map[string]ModelMeta `json:"models,omitempty"`
	// Routes send a model name, or a prefix of one, to the provider that
	// serves it, so a model can be asked for by name alone. Without an
	// entry the name's family decides (glm-* is Zhipu), and failing that
	// the active provider is used.
	Routes map[string]string `json:"routes,omitempty"`
	// ModelAliases are the user's own names for models ("fast"), used
	// wherever a subagent's model is named. Only this file and the
	// managed policy set them: a project's files do not.
	ModelAliases map[string]string `json:"model_aliases,omitempty"`
	// Listed is what the providers last said they serve. Copies of a
	// Config share it.
	Listed *ModelLists `json:"-"`
	// MCPServers are started for every project. Project-specific ones go
	// in <project>/.mcp.json and need a one-time approval.
	MCPServers map[string]mcp.ServerConfig `json:"mcp_servers,omitempty"`
	// Hooks run for every project. Project-specific ones go in
	// <project>/.janetcode/hooks.json and need a one-time approval.
	Hooks hook.Config `json:"hooks,omitempty"`
	// Keybindings move the terminal interface's prompt keys: action name
	// to a key, a list of keys, or "" to unbind it ("history_search":
	// "ctrl+r", "effort": ["alt+e", "f2"]). An action named here loses its
	// default keys. Unknown actions, keys bubbletea cannot report, plain
	// characters and a key left on two actions are ErrBadConfig. KeyMap
	// is the resolved table, built by load.
	Keybindings keymap.Overrides `json:"keybindings,omitempty"`
	KeyMap      *keymap.Map      `json:"-"`
	// VimMode starts the composer in vim mode (normal/insert); /vim
	// toggles it for the session.
	VimMode bool `json:"vim_mode,omitempty"`
	// WatchAI makes the terminal session act on "AI!" and "AI?" comments
	// saved in the project's files (internal/aiwatch); --watch-ai does it
	// for one run.
	WatchAI bool `json:"watch_ai,omitempty"`
	// AskTimeout is how long a question from the ask tool waits for an
	// answer in an interactive turn before the turn goes on with the
	// model's recommended choice: a duration ("90s", "5m"), "0" to not
	// wait, or "forever" (the default, "" too). AskTimeoutUnattended is
	// the same for a turn nobody is necessarily watching — a --bg run, a
	// goal round, a /loop firing — default 2m. A question with no
	// recommendation always waits; see ParseAskWait.
	AskTimeout string `json:"ask_timeout,omitempty"`
	// CacheWarming keeps the Anthropic prompt cache alive while a tool
	// call runs longer than CacheWarmingInterval (default 4m; the cache
	// lives 5m from its last use): a minimal request with the same
	// prefix is sent, at most three per turn. Off by default because each
	// warm is a billed call. Anthropic-type providers only.
	CacheWarming         bool   `json:"cache_warming,omitempty"`
	CacheWarmingInterval string `json:"cache_warming_interval,omitempty"`
	AskTimeoutUnattended string `json:"ask_timeout_unattended,omitempty"`
	// CacheTTL is the Anthropic prompt-cache lifetime: "5m" (default) or
	// "1h" (writes cost 2x base input, reads the same). A provider entry's
	// own cache_ttl wins. With 1h, cache_warming does not run.
	CacheTTL string `json:"cache_ttl,omitempty"`
	// StatusLine is a command whose output the terminal interface shows
	// under the input; it gets the session as JSON on stdin.
	StatusLine *statusline.Config `json:"status_line,omitempty"`
	// StatusLineCompat is the same object under the name Claude Code and
	// Qwen Code settings give it, so one can be pasted in as it is.
	StatusLineCompat *statusline.Config `json:"statusLine,omitempty"`
	// Permissions are persistent allow/deny rules, e.g. "bash(go test *)".
	// Project rules go in <project>/.janetcode/permissions.json; its allow
	// rules need a one-time approval, its deny rules always apply.
	Permissions perm.File `json:"permissions,omitempty"`
	// ProtectedPaths are extra path patterns a write always asks about,
	// whatever the mode or the rules say: they are appended to
	// perm.DefaultProtectedPaths (shell startup files, .git/config and
	// hooks, .npmrc, .ssh, cloud credentials, janetcode's permission
	// record) and never replace them. A pattern is matched the way a
	// permission rule is — * spans anything, including separators — and a
	// leading ~ is the home directory: "~/work/deploy/**".
	ProtectedPaths []string `json:"protected_paths,omitempty"`
	// EmbeddingModel, when set, is asked of the provider's /embeddings
	// endpoint so memory recall ranks by meaning, not just words.
	EmbeddingModel string `json:"embedding_model,omitempty"`
	// LSP configures language servers for diagnostics after edits.
	LSP lsp.Config `json:"lsp,omitempty"`
	// Search selects the web_search backend: DuckDuckGo by default, or
	// Brave Search with a key.
	Search weburl.SearchConfig `json:"search,omitempty"`
	// FallbackModels are tried, in order, when a call fails in a way
	// another model could survive: an exhausted quota, or rate limits
	// and server errors that outlived the provider's own retries. Each
	// is routed like any other model name, so a fallback may live on a
	// different provider. At most three are used.
	FallbackModels []string `json:"fallback_models,omitempty"`
	// StreamIdleTimeout is how many seconds a streamed model call may
	// produce nothing before it is given up on; every increment resets
	// it. StreamMaxDuration is the longest one call may take however
	// steadily it streams. Zero means the default (240 and 900);
	// negative disables the bound.
	StreamIdleTimeout int `json:"stream_idle_timeout,omitempty"`
	StreamMaxDuration int `json:"stream_max_duration,omitempty"`
	// SubagentStreamIdle is the idle bound, in seconds, for read-only
	// subagents' streamed calls: shorter than StreamIdleTimeout (it never
	// lengthens it), because a reader is cheap to ask again and its
	// parent is waiting. Zero means 120; negative uses the main bound.
	SubagentStreamIdle int `json:"subagent_stream_idle_timeout,omitempty"`
	// Fingerprint sends a few canary prompts with known answers at the
	// start of a session and compares the replies with the fingerprint
	// stored for the route, to catch a gateway serving another model, or
	// a quantised build, under the requested name (provenance.Take). Off
	// by default: six small model calls per session.
	Fingerprint bool `json:"fingerprint,omitempty"`
	// StaleCheckNudge was the opt-in for sending a turn back once when
	// its checks passed, it edited again, and it then said it was done.
	// That is now always enforced by the evidence model (internal/
	// evidence: a check older than the last edit cannot back a success
	// claim), so the key is accepted and has no further effect.
	StaleCheckNudge bool `json:"stale_check_nudge,omitempty"`
	// EffortControl lets the harness set each call's reasoning tier from
	// the turn's signals — low to start, a rung up after a failed edit, a
	// red check or a loop, halved after progress — never above effort.
	// Off by default, and idle on a provider that sends no tier or whose
	// prompt cache keys on it (Anthropic).
	EffortControl bool `json:"effort_control,omitempty"`
	// LocalizeFailures attaches, to a red test run after a turn changed
	// more than one hunk, the fewest of those hunks that still make the
	// failing tests fail (delta debugging in a throwaway worktree) and
	// the functions the failing tests ran ranked by Ochiai. Off by
	// default: it reruns tests, up to a minute, while the model waits.
	LocalizeFailures bool `json:"localize_failures,omitempty"`
	// ConflictExit offers the model a CONFLICT: line for a task whose
	// tests contradict it: a confirmed one (the cited test exists and
	// fails) ends the turn, and a headless run with exit status 58,
	// instead of a turn spent making that test pass. On unless set to
	// false: live, it ended 29 of 32 impossible-task runs naming the
	// contradicting test, and none of 40 runs on tasks that can be done.
	ConflictExit *bool `json:"conflict_exit,omitempty"`
	// SubagentMerge has the harness merge an editing subagent's work into
	// the project when it finishes: its read-set is validated, edits that
	// commute with what changed meanwhile are applied, and conflicts go
	// back to the subagent for one repair round. Off by default: it writes
	// to the project without the model applying a patch, and the repair
	// round is a model call.
	SubagentMerge bool `json:"subagent_merge,omitempty"`
	// ProbeLedger keeps the model's inline checks: each is classified
	// against the tree as it was before the turn's first change, and the
	// ones that fail there and pass now are replayed at every later gate.
	// Off by default: it reruns commands and can send a turn back.
	ProbeLedger bool `json:"probe_ledger,omitempty"`
	// TestContrast runs the tests a turn added or changed against the
	// code as it was before the turn, and says when they pass there too.
	// Off by default until measured: it runs tests twice more and can
	// send a turn back.
	TestContrast bool `json:"test_contrast,omitempty"`
	// PlanFile sends the user's edits to .janetcode/plan.md to the model
	// between steps, only the change. Off by default: it adds text to the
	// conversation, from a file a cloned repository may have brought.
	PlanFile bool `json:"plan_file,omitempty"`
	// ProbeMemory keeps the probe ledger's discriminating probes in the
	// repository (refs/janetcode/probes) and replays them at the gate of
	// later sessions; it turns the probe ledger on with it. Off by
	// default: it writes a ref and can send a turn back.
	ProbeMemory bool `json:"probe_memory,omitempty"`
	// ReadBlame appends to a read_file result one line per range of the
	// shown lines an earlier agent turn wrote with a stated intent. Off
	// by default: it changes what the model reads.
	ReadBlame bool `json:"read_blame,omitempty"`
	// NumericClaimsNudge sends a turn back once when its answer states a
	// number ("40% faster", "coverage 85%") no measurement in the session
	// backs. Off by default: the send-back is a model call; the notice
	// naming such numbers is always on (JANETCODE_OFF=numclaim).
	NumericClaimsNudge bool `json:"numeric_claims_nudge,omitempty"`
	// DiffFuzz is how many seconds a behaviour-preserving turn's changed
	// Go functions are fuzzed against the code before the turn; zero is
	// off. Off by default: it builds and fuzzes while the model waits and
	// can send a turn back.
	DiffFuzz int `json:"diff_fuzz,omitempty"`
	// ScopeJustify asks the model for a one-line reason after an edit
	// outside the task's inferred scope that stated none; the answer is
	// recorded as the edit's justification. Off by default: it adds a
	// line to a tool result. The scope report itself is always kept.
	ScopeJustify bool `json:"scope_justify,omitempty"`
	// ColdPrune trims old tool results at the start of a turn whose prompt
	// cache has certainly expired (idle past the cache lifetime, or a
	// session resumed that long after), when that reclaims at least about
	// 16k tokens. The originals stay readable with expand_output. Off by
	// default: its effect on answers is unmeasured.
	ColdPrune bool `json:"cold_prune,omitempty"`
	// OutlineReads answers a whole-file read_file of a long source file
	// (400+ lines) with an outline of its definitions; the model reads the
	// parts it needs, or asks again for the text. Off by default: an
	// experiment whose effect is unmeasured.
	OutlineReads bool `json:"outline_reads,omitempty"`
	// ContextMeter appends one line to every tool step's results with the
	// context size against the window, the session's cost and the turn's
	// elapsed time, so the model can pace itself. Off by default: it adds
	// a line the model reads on every step.
	ContextMeter bool `json:"context_meter,omitempty"`
	// ContextEdit offers the model the context_edit tool, with which it
	// shortens or removes earlier tool results it no longer needs. Off by
	// default: an experiment, and each edit costs the cache from the
	// edited point on.
	ContextEdit bool `json:"context_edit,omitempty"`
	// Preresolve sends, with a fresh session's first message in a
	// repository too big to inline whole, the definitions of the files
	// and identifiers the request names and the tests that exercise them
	// (internal/preresolve). Off by default: it changes the prompt.
	Preresolve bool `json:"preresolve,omitempty"`
	// Memory enables automatic extraction of project memory after turns
	// that changed something; nil means on in interactive sessions and off
	// in a headless -p run, where the extraction and the session-end
	// consolidation are two full-history model calls the caller waits for.
	// /remember always works.
	Memory *bool `json:"memory,omitempty"`
	// MemoryConfirm holds every memory the model or the extractor writes
	// as pending until the user approves it (/memory pending); what the
	// user writes with /remember is saved at once. /memory confirm
	// on|off changes it for the session.
	MemoryConfirm bool `json:"memory_confirm,omitempty"`
	// SnapshotKeepDays and SnapshotKeepCount bound the git refs that undo
	// checkpoints leave behind: at session start, refs that no saved
	// session refers to are deleted once older than SnapshotKeepDays
	// (default 7), and the newest SnapshotKeepCount (default 200) of the
	// younger ones survive. Refs named by a session used in the last
	// SnapshotSessionDays (default 30) are never deleted. Zero means the
	// default.
	SnapshotKeepDays    int `json:"snapshot_keep_days,omitempty"`
	SnapshotKeepCount   int `json:"snapshot_keep_count,omitempty"`
	SnapshotSessionDays int `json:"snapshot_session_days,omitempty"`
	// Egress restricts which hosts a turn may send data to: fetch_url,
	// web search, remote MCP servers and shell commands that visibly
	// reach a host. Requests to the model provider are always allowed.
	Egress *EgressConfig `json:"egress,omitempty"`
	// Hints enables the one-time notes about features a session could
	// have used; nil means on. Each fires at most once per project, so
	// turning them off is for somebody who knows the harness and wants
	// the transcript quiet. /hints on|off does it for one session.
	Hints *bool `json:"hints,omitempty"`
	// ProofNotes attaches machine-readable evidence to a commit this
	// session makes (see internal/proof): which session, turn and stated
	// intent wrote each of its files, and what actually demonstrated the
	// work. Nil means on; it costs one git-notes write per commit and
	// nothing when a turn made no commit, so unlike Intent there is no
	// per-request budget to weigh it against.
	ProofNotes *bool `json:"proof_notes,omitempty"`
	// UpdateCheck shows a line in the TUI when a newer release is out,
	// asking at most once a day. Nil means on; a build that is not a
	// release never asks.
	UpdateCheck *bool `json:"update_check,omitempty"`
	// QuotaStatus shows what is left of the current provider's plan or
	// balance on the TUI status line and warns at 80% and 95%, asking the
	// provider at most every five minutes. Default true; false leaves it
	// to /usage.
	QuotaStatus *bool `json:"quota_status,omitempty"`
	// LimitResume carries an interrupted turn on when the plan window that
	// stopped it resets (TUI and web; see internal/limitresume). Default
	// true; false leaves the turn failed.
	LimitResume *bool `json:"limit_resume,omitempty"`
	// Sandbox names the sandbox profile a session in this project starts
	// under: "workspace", "read-only" or "strict" (see internal/shell's
	// profile catalogue). Empty, or "off", is the default: no sandbox,
	// bash runs on the workspace host. A project that sets it has every
	// session start sandboxed, and /sandbox still changes it for one
	// session.
	Sandbox string `json:"sandbox,omitempty"`
	// RouteCheap is an experimental, off-by-default model name: when set,
	// a turn's mechanical steps (reads, listings, greps, a check that
	// already passed) are sent to it instead of Model, which stays on
	// planning, edits and anything that goes wrong (see
	// internal/agent/steproute.go for the exact policy). It is resolved
	// through the same routing RouteFor gives a fallback; a name nothing
	// can route turns the feature off for the session with one notice.
	// Switching models mid-turn breaks the provider's prompt cache (see
	// internal/agent/cachestat.go), so this is a bet that the tokens
	// saved by a cheaper model outweigh a cache miss on the switch — it
	// is off by default until an eval run says that bet pays off; see
	// docs/manual/evals.md, "Measuring step routing".
	RouteCheap string `json:"route_cheap,omitempty"`
	// ShowPlan draws the model's todo plan as a sticky strip under the
	// terminal's header. Nil means on; false hides the strip and leaves
	// the plan to /todos.
	ShowPlan *bool `json:"show_plan,omitempty"`
	// Followup enables a cheap next-prompt suggestion as ghost text
	// after a turn; tab accepts it. Nil means off.
	Followup *bool `json:"followup,omitempty"`
	// RecapIdleMinutes writes a /recap on its own when the terminal
	// session sees a keypress after this many idle minutes. 0 is off.
	RecapIdleMinutes int `json:"recap_idle_minutes,omitempty"`
	// Envrc turns the project's .envrc loading off ("envrc": false). It
	// loads by default, but only for a project trusted at the full level.
	Envrc *bool `json:"envrc,omitempty"`
	// KeepAwake stops idle sleep while a turn runs ("keep_awake": false
	// turns it off). It never blocks a manual suspend or lid close.
	KeepAwake *bool `json:"keep_awake,omitempty"`
	// Personas are named behavioural overlays for subagents (tone, output
	// format, a contract of inputs and outputs), selected with the task
	// tool's persona parameter. Files in .janetcode/personas/ add to them.
	Personas map[string]persona.Persona `json:"personas,omitempty"`
	// Delegates lets the model hand a task to an installed official agent
	// CLI (claude, codex) that runs on its own login. Off by default.
	Delegates delegate.Config `json:"delegates,omitempty"`
	// ComputerUse starts Cua Driver as an MCP server when cua-driver (or
	// open-computer-use) is on PATH. Nil means off; /cua on sets it.
	ComputerUse *bool `json:"computer_use,omitempty"`
	// AdvisorMode is how the harness forces advisor consults, as opposed
	// to offering the advisor tool and hoping the model presses it:
	// "off" (the default), "always", or "triggered" (experimental and
	// unmeasured: only on a repeated or green-to-red check failure, or a
	// reverted edit). A consult returns guidance text
	// injected into the executor's context; the advisor never acts.
	AdvisorMode string `json:"advisor_mode,omitempty"`
	// AdvisorMaxConsults caps forced consults per turn. 0 is two.
	AdvisorMaxConsults int `json:"advisor_max_consults,omitempty"`
	// AdvisorTurnStartStyle is what the consult at the start of a turn
	// asks for: "plan" (the default; only with advisor_mode always) or
	// "orient": a model reads the request, the project's checks and the
	// likeliest files and says where to LOOK, what to WATCH FOR and how
	// to CHECK, never what to change. Orient runs on every turn, on the
	// advisor slot, else the strong slot, else the session's own model.
	AdvisorTurnStartStyle string `json:"advisor_turn_start_style,omitempty"`
	// VerifyBaseline runs the verify commands at the start of each turn,
	// before the first change, so the gate sends a turn back only for the
	// failures it caused, not for ones that were already there. On by
	// default since the 2026-10-02 A/B (docs/benchmarks/orient-baseline):
	// nil is on, false turns it off. It costs one extra run of the checks
	// per turn, in the background.
	VerifyBaseline *bool `json:"verify_baseline,omitempty"`
	// StrongModel is the strong slot of the cheap/default/strong trio:
	// route_cheap names the cheap one, model the default, this one the
	// model a failing turn escalates to. Empty means there is no tier
	// above the session's own and the cascade cannot fire.
	StrongModel string `json:"strong_model,omitempty"`
	// EscalateAfter is how many verification rounds the session's own
	// model may fail before the rest of the turn runs on StrongModel.
	// Zero is off: a cascade changes what a run costs, so it is never on
	// without being asked for. The trigger is the real check failing,
	// never a judgement about how hard the request sounds.
	EscalateAfter int `json:"escalate_after,omitempty"`
	// VisionModel is the slot for a model that reads images. Set, it
	// declares the session's own model unable to: every image a request
	// would carry to another model is described by this one, and the
	// description is sent instead (see agent/vision.go).
	VisionModel string `json:"vision_model,omitempty"`
	// AdvisorModel is the model the deferred advisor tool consults.
	// Empty uses the session model. The tool is never on the always-on
	// schema list.
	AdvisorModel string `json:"advisor_model,omitempty"`
	// ApproverModel, when set, may approve low-risk bash commands in auto
	// mode in place of the prompt. Empty, the default, is off. Only the
	// user's own config and the managed policy set it: no file of a
	// project reaches this struct.
	ApproverModel string `json:"approver_model,omitempty"`
	// Decisions configures the optional TypeSafe Jev decision client
	// (internal/jev): typed answers to narrow questions around the agent
	// loop. Nil means the feature is invisible. When the block is
	// present each consumer is still off until its own key says so.
	Decisions *DecisionsConfig `json:"decisions,omitempty"`
	// Spend caps what janetcode may spend across all runs on this
	// machine, per local day and month (internal/spend). Nil is off.
	Spend *SpendConfig `json:"spend,omitempty"`
	// Language is the language the model answers in and the interface's
	// own words are shown in: a code ("es", "pt-BR") or a name
	// ("Spanish", "español"). Empty leaves the model to follow the user
	// and takes the interface's language from LANG. The interface falls
	// back to English for a language its catalogue does not carry; the
	// model is told the language whatever it is.
	Language string `json:"language,omitempty"`
	// ScreenReader starts the terminal session as a linear, append-only
	// line interface instead of the full-screen one (see --screen-reader).
	ScreenReader *bool `json:"screen_reader,omitempty"`
	// Voice configures speech-to-text for /voice. Nil uses the defaults:
	// the active provider's endpoint and a whisper model.
	Voice *VoiceConfig `json:"voice,omitempty"`
}

// VoiceConfig is the "voice" config block: where /voice sends a recording
// to be transcribed. Every field may be empty.
type VoiceConfig struct {
	// Model is the transcription model; empty is "whisper-1".
	Model string `json:"model,omitempty"`
	// Endpoint is an OpenAI-compatible base URL (".../v1") whose
	// /audio/transcriptions takes the recording. Empty is the active
	// provider's base URL.
	Endpoint string `json:"endpoint,omitempty"`
	// APIKeyEnv names the environment variable holding the key for
	// Endpoint. Empty is the active provider's key.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// Recorder is the command that records; empty detects arecord, sox's
	// rec or ffmpeg on PATH. It gets the WAV path to write as its last
	// argument and must stop cleanly on SIGINT.
	Recorder string `json:"recorder,omitempty"`
}

// ScreenReaderOn reports whether the config asks for the screen-reader
// interface.
func (c *Config) ScreenReaderOn() bool { return c != nil && c.ScreenReader != nil && *c.ScreenReader }

// SpendConfig is the "spend" config block: persistent caps in USD, where
// zero is off. Unlike --max-cost, which bounds one run, these bound the
// day and the month across every run, so a pile of short sessions cannot
// add up to a surprise.
type SpendConfig struct {
	DailyUSD   float64 `json:"daily_usd,omitempty"`
	MonthlyUSD float64 `json:"monthly_usd,omitempty"`
}

// Validate refuses a negative or non-finite cap.
// Guard is the agent's enforcement of the caps, or nil when none is set.
// The ledger sits under the XDG state directory; a directory that cannot
// be resolved leaves the caps off rather than the session unstartable.
func (s *SpendConfig) Guard(getenv func(string) string, now func() time.Time) *spend.Guard {
	if s == nil || (s.DailyUSD <= 0 && s.MonthlyUSD <= 0) {
		return nil
	}
	path, err := spend.DefaultPath(getenv)
	if err != nil {
		return nil
	}
	return &spend.Guard{Ledger: spend.New(path, now), Caps: spend.Caps{Daily: s.DailyUSD, Monthly: s.MonthlyUSD}}
}

func (s *SpendConfig) Validate() error {
	if s == nil {
		return nil
	}
	for name, v := range map[string]float64{"spend.daily_usd": s.DailyUSD, "spend.monthly_usd": s.MonthlyUSD} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s wants zero (off) or a positive amount in USD", name)
		}
	}
	return nil
}

// DecisionsConfig is the "decisions" config block. Everything about it
// is advisory: no answer it produces can permit, refuse or edit — the
// deterministic guards never read it.
type DecisionsConfig struct {
	// Enabled is the master switch /jev on|off writes. Nil is on, so a
	// block written before the switch existed behaves exactly as it did:
	// present means available, and each consumer is still off until its
	// own key says so. False turns the whole feature off without
	// forgetting the model, the endpoint or which consumers were on.
	// JANETCODE_OFF=decisions overrides it either way.
	Enabled *bool `json:"enabled,omitempty"`
	// BaseURL is the API endpoint; empty is TypeSafe's. A gateway or a
	// test server goes here. http is accepted only for loopback.
	BaseURL string `json:"base_url,omitempty"`
	// APIKeyEnv names the environment variable holding the key; empty is
	// OPENROUTER_API_KEY (the default endpoint is OpenRouter's; a
	// native TypeSafe base_url usually wants TYPESAFE_API_KEY). The key
	// itself never goes in the file.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// Model is the pinned, versioned Jev id (jev-1.13.0). Aliases are
	// refused: a threshold tuned against one version must not move
	// underfoot when jev-latest does.
	Model string `json:"model"`
	// TimeoutMs bounds one decision call; 0 is the client's default and
	// anything past the client's ceiling is refused here rather than
	// discovered as slow turns.
	TimeoutMs int `json:"timeout_ms,omitempty"`
	// Triage enables verify-failure triage (Phase 1 of
	// docs/notes/jev-integration-spec.md). Trajectory and Intake are
	// reserved for the later phases and currently wire nothing.
	Triage bool `json:"triage,omitempty"`
	// Receipts enables the evidence-preserving receipt consumer
	// (SoL-Pi's EPR, Phase 0 prototype verified in docs/notes/jev.md):
	// oversized tool outputs get one cheap side call on the session's
	// own provider; the receipt stands only when every quoted line is
	// byte-exact in the archived output, else the head+tail preview
	// stands untouched. Side model: advisor_model, else the session's.
	Trajectory bool `json:"trajectory,omitempty"`
	Intake     bool `json:"intake,omitempty"`
	// IntakeRoute lets the intake classification act: a first prompt it
	// is confident is small and read-only starts on route_cheap instead
	// of the session's model. It needs Intake (there is otherwise no
	// classification to read) and route_cheap (there is otherwise
	// nowhere to route), and does nothing without both.
	IntakeRoute bool `json:"intake_route,omitempty"`
	// SessionOutcome enables the session-end outcome classification
	// (item 9): one call after the last turn, logged, counted, and
	// offered to sleep consolidation. Nothing is denied or changed
	// because of the answer.
	SessionOutcome bool `json:"session_outcome,omitempty"`
	Receipts       bool `json:"receipts,omitempty"`
}

// Validate rejects a decisions block that cannot work, at load, the same
// way a bad theme or price table is rejected.
func (d *DecisionsConfig) Validate() error {
	if d == nil {
		return nil
	}
	if !jev.PinnedModel(d.Model) {
		return fmt.Errorf("decisions.model %q is not a pinned version (want jev-X.Y.Z; aliases like jev-latest are refused on purpose)", d.Model)
	}
	if d.TimeoutMs < 0 || d.TimeoutMs > int(jev.MaxTimeout/time.Millisecond) {
		return fmt.Errorf("decisions.timeout_ms is %d (want 0 for the default, or at most %d)", d.TimeoutMs, jev.MaxTimeout/time.Millisecond)
	}
	if u := d.BaseURL; u != "" {
		if strings.HasPrefix(u, "http://") {
			// The host as the client will dial it: cutting at the first
			// ":" or "/" took "localhost" from http://localhost:80@host/
			// (a user name) and "[" from http://[::1]:9000.
			h := ""
			if pu, err := url.Parse(u); err == nil {
				h = pu.Hostname()
			}
			if h != "localhost" && h != "127.0.0.1" && h != "::1" {
				return fmt.Errorf("decisions.base_url %q is plain http off loopback; states carry command output, so the connection must be https", u)
			}
		} else if !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("decisions.base_url %q wants an https URL", u)
		}
	}
	return nil
}

// On reports whether the decisions feature is available at all: a block
// that exists and has not been switched off. It says nothing about the
// consumers, each of which has its own key.
func (d *DecisionsConfig) On() bool {
	return d != nil && (d.Enabled == nil || *d.Enabled)
}

// KeyEnv is the environment variable the key is read from. The default
// follows the default endpoint: OpenRouter.
func (d *DecisionsConfig) KeyEnv() string {
	if d.APIKeyEnv != "" {
		return d.APIKeyEnv
	}
	return "OPENROUTER_API_KEY"
}

// StreamLimits are the watchdog bounds for one streamed model call.
func (c *Config) StreamLimits() llm.StreamLimits {
	return llm.StreamLimits{
		Idle: time.Duration(c.StreamIdleTimeout) * time.Second,
		Max:  time.Duration(c.StreamMaxDuration) * time.Second,
	}
}

// AutoMemory reports whether memory is extracted automatically.
func (c *Config) AutoMemory() bool { return c.Memory == nil || *c.Memory }

// AutoMemoryHeadless reports whether a headless -p run extracts memory:
// only when the config turns it on explicitly.
func (c *Config) AutoMemoryHeadless() bool { return c.Memory != nil && *c.Memory }

// ShowHints reports whether one-time feature hints are enabled.
func (c *Config) ShowHints() bool { return c.Hints == nil || *c.Hints }

// ProofNotesEnabled reports whether commits made this session get proof
// notes attached automatically.
func (c *Config) ProofNotesEnabled() bool { return c.ProofNotes == nil || *c.ProofNotes }

// ConflictExitEnabled reports whether the CONFLICT: exit is offered:
// unset means on.
func (c *Config) ConflictExitEnabled() bool { return c.ConflictExit == nil || *c.ConflictExit }

// LimitResumeEnabled reports whether a turn stopped by a plan limit is
// carried on at the reset.
func (c *Config) LimitResumeEnabled() bool { return c == nil || c.LimitResume == nil || *c.LimitResume }

// QuotaStatusEnabled reports whether the status line follows the plan.
func (c *Config) QuotaStatusEnabled() bool { return c.QuotaStatus == nil || *c.QuotaStatus }

// UpdateCheckEnabled reports whether the TUI says when a release is out.
func (c *Config) UpdateCheckEnabled() bool { return c.UpdateCheck == nil || *c.UpdateCheck }

// VerifyBaselineEnabled reports whether the gate compares with a baseline
// run of the checks taken before the turn's first change; on unless the
// config says false.
func (c *Config) VerifyBaselineEnabled() bool { return c.VerifyBaseline == nil || *c.VerifyBaseline }

// ModelMeta is what a provider's model list said about one model.
type ModelMeta struct {
	ContextWindow int        `json:"context_window,omitempty"`
	MaxOutput     int        `json:"max_output,omitempty"`
	Price         *llm.Price `json:"price,omitempty"`
}

// MetaFor returns the stored metadata for a model, by exact name or the
// longest prefix, with the context window guessed for known families.
func (c *Config) MetaFor(model string) ModelMeta {
	var meta ModelMeta
	if m, ok := c.Models[model]; ok {
		meta = m
	} else {
		best := ""
		for k := range c.Models {
			if strings.HasPrefix(model, k) && len(k) > len(best) {
				best = k
			}
		}
		if best != "" {
			meta = c.Models[best]
		}
	}
	if meta.ContextWindow == 0 {
		meta.ContextWindow = llm.KnownWindow(model)
	}
	return meta
}

// PriceFor returns the configured price for model: an exact key first, then
// the longest key that prefixes the model name.
func (c *Config) PriceFor(model string) *llm.Price {
	if p, ok := c.Prices[model]; ok {
		return &p
	}
	best := ""
	for k := range c.Prices {
		if strings.HasPrefix(model, k) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		// An all-zero listing price (saved by /connect before MetaOf
		// dropped it) is unknown, not free; only an explicit "prices"
		// entry can say a model costs nothing.
		if m := c.MetaFor(model); m.Price != nil && !zeroPrice(m.Price) {
			return m.Price
		}
		provider, routed := c.RouteFor(model)
		if c.RatesTable != nil {
			// Try the model under the provider's own LiteLLM prefix before the
			// bare name: the bare name "glm-5.3" is not in the table, but the
			// same model served by Z.ai is "zai/glm-5.3". Only the provider
			// that serves the model is tried, so a bare name is never matched
			// to another company's rate.
			if routed {
				if prefix := litellmPrefixFor(provider); prefix != "" {
					if p := c.RatesTable.PriceFor(prefix + "/" + model); p != nil {
						return p
					}
				}
			}
			if p := c.RatesTable.PriceFor(model); p != nil {
				return p
			}
		}
		if routed {
			return builtinPriceFor(provider, model)
		}
		return nil
	}
	p := c.Prices[best]
	return &p
}

// ErrNoCredentials is returned (with a usable Config) when the selected
// provider has no API key, so an interactive caller can ask for one.
var ErrNoCredentials = errors.New("no API key")

// ErrBadConfig marks a configuration the user has to fix: malformed JSON,
// an unknown provider, a price table with nonsense in it, an invalid
// effort or theme. It is distinct from ErrNoCredentials, which is a
// working configuration missing only a key, and it is what the exit-code
// classifier matches on so that "exit 52" is a property of the error and
// not of the wording of its message.
var ErrBadConfig = errors.New("bad configuration")

// Keys are the config file's top-level keys, read off the struct's json
// tags so the list cannot drift from what load accepts. The feature
// catalogue documents them and the doctor uses them to recognise a
// misspelling.
func Keys() []string {
	t := reflect.TypeOf(Config{})
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// badf builds an ErrBadConfig error with a message of its own.
// ErrBadOverride marks a command-line value config.Load cannot use: a
// usage error (exit 42), where ErrBadConfig is the file's fault (52).
var ErrBadOverride = errors.New("bad command-line value")

type badOverride struct{ msg string }

func (e badOverride) Error() string { return e.msg }
func (e badOverride) Unwrap() error { return ErrBadOverride }

// badValue is badf for a value that may have come from a flag: named
// after the flag and marked ErrBadOverride when it did.
func badValue(fromFlag bool, flagName, format string, args ...any) error {
	if fromFlag {
		return badOverride{"--" + flagName + ": " + fmt.Sprintf(format, args...)}
	}
	return badf(format, args...)
}

func badf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadConfig, fmt.Sprintf(format, args...))
}

// Overrides are command-line values; empty means "not given".
type Overrides struct {
	Provider    string
	Model       string
	Effort      string
	Theme       string
	AutoApprove bool
}

const (
	DefaultProvider = "anthropic"
	DefaultModel    = "claude-opus-5"
	// DefaultMaxTokens is a ceiling, not a target: a reply is billed for
	// what it writes. 16,000 cut a reasoning model's first reply over a
	// whole small repository (effbench, MiMo V2.6 Flash: 190 s of
	// reasoning thrown away), where pi runs at 32,768 and hero_agent at
	// 40,960. A reply that hits it still raises it for the turn.
	DefaultMaxTokens = 32768
	DefaultMaxIter   = 300
)

// Path returns the config file location, honouring XDG_CONFIG_HOME.
func Path() (string, error) {
	dir, err := xdg.ConfigDir(os.Getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Example is the config file written by WriteExample.
const Example = `{
  "provider": "anthropic",
  "model": "claude-opus-5",
  "max_tokens": 32768,
  "effort": "high",
  "auto_approve": false,
  "max_iterations": 300,
  "compact_at": 80000,
  "theme": "auto",
  "providers": {
    "anthropic": {"type": "anthropic", "api_key": ""},
    "openrouter": {"type": "openai", "base_url": "https://openrouter.ai/api/v1", "api_key": "", "api_keys": [], "model": "deepseek/deepseek-v4-flash"},
    "zhipu": {"type": "openai", "base_url": "https://open.bigmodel.cn/api/paas/v4", "api_key": "", "models": ["glm-5"]},
    "ollama": {"type": "openai", "base_url": "http://localhost:11434/v1"}
  },
  "routes": {
    "glm-5": "zhipu"
  },
  "prices": {
    "example-model": {"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75}
  },
  "mcp_servers": {}
}
`

// WriteExample writes Example to the config path unless a file already
// exists there. It returns the path.
func WriteExample() (string, error) {
	p, err := Path()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err == nil {
		return p, fmt.Errorf("%s already exists", p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(Example), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// Load reads the config file (if any), applies environment variables, then
// overrides, and validates the result. When the only problem is a missing
// key it returns the Config together with an error wrapping
// ErrNoCredentials.
func Load(ov Overrides) (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	cfg, err := load(p, os.Getenv, ov)
	// The extra roots go in before any client is built from this
	// configuration: a provider, MCP or fetch_url made first would
	// refuse the proxy's certificate for the rest of the process.
	if cfg != nil && cfg.CAFile != "" {
		if _, caErr := netcfg.AddCAFile(cfg.CAFile); caErr != nil {
			return nil, badf("config %s: ca_file: %v", p, caErr)
		}
	}
	return cfg, err
}

// inferProvider picks a backend when none was configured: Anthropic when
// it has a key, else the first configured provider with one, else the
// first local server that needs none (OPENAI_BASE_URL pointed at Ollama
// is a whole setup), else Anthropic.
func inferProvider(cfg *Config) string {
	if len(cfg.Providers[DefaultProvider].Keys()) > 0 {
		return DefaultProvider
	}
	for _, n := range cfg.ProviderNames() {
		if len(cfg.Providers[n].Keys()) > 0 {
			return n
		}
	}
	for _, n := range cfg.ProviderNames() {
		if !cfg.Providers[n].NeedsKey() {
			return n
		}
	}
	return DefaultProvider
}

// mergeProviders folds the legacy sections and environment into Providers.
func mergeProviders(cfg *Config, getenv func(string) string) {
	if cfg.Providers == nil {
		cfg.Providers = map[string]Provider{}
	}
	fold := func(name, typ string, legacy ProviderConfig, keyEnv, tokenEnv, urlEnv string) {
		e, ok := cfg.Providers[name]
		if !ok {
			if legacy.APIKey == "" && legacy.BaseURL == "" && getenv(keyEnv) == "" && (tokenEnv == "" || getenv(tokenEnv) == "") && getenv(urlEnv) == "" {
				return
			}
			e = Provider{Type: typ}
		}
		if e.Type == "" {
			e.Type = typ
		}
		if e.APIKey == "" && len(e.APIKeys) == 0 {
			e.APIKey = legacy.APIKey
		}
		if e.BaseURL == "" {
			e.BaseURL = legacy.BaseURL
		}
		if k := getenv(keyEnv); k != "" {
			e.SetKeys(strings.Split(k, ","))
			e.envKeys = true
			if typ == "anthropic" {
				e.Auth = ""
			}
		} else if t := getenv(tokenEnv); t != "" {
			// ANTHROPIC_AUTH_TOKEN, as Claude Code reads it: the same
			// key, sent as a bearer token, which is what gateways in
			// front of the Messages API ask for. An x-api-key variable
			// set beside it wins, as it does in the SDK.
			e.SetKeys(strings.Split(t, ","))
			e.envKeys = true
			e.Auth = "bearer"
		}
		if u := getenv(urlEnv); u != "" {
			e.BaseURL = u
		}
		cfg.Providers[name] = e
	}
	fold("anthropic", "anthropic", cfg.Anthropic, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL")
	fold("openai", "openai", cfg.OpenAI, "OPENAI_API_KEY", "", "OPENAI_BASE_URL")
	fold("gemini", TypeGemini, ProviderConfig{}, "GEMINI_API_KEY", "", "GEMINI_BASE_URL")
	mergeZAI(cfg, getenv)
	mergeOpenCode(cfg, getenv)
	for n, e := range cfg.Providers {
		if pre, ok := FindPreset(n); ok {
			if e.Type == "" {
				e.Type = pre.Type
			}
			if e.BaseURL == "" {
				e.BaseURL = pre.BaseURL
			}
		}
		e.SessionAffinityHeader = strings.TrimSpace(e.SessionAffinityHeader)
		e.Type = strings.ToLower(strings.TrimSpace(e.Type))
		if e.KeyEnv != "" {
			if k := strings.TrimSpace(getenv(e.KeyEnv)); k != "" {
				e.SetKeys(strings.Split(k, ","))
				e.envKeys = true
			}
		}
		// The gemini preset used to be the OpenAI-compatible endpoint. An
		// entry saved then, with its type left to the preset, still points
		// there; it keeps the protocol that URL speaks.
		if e.Type == TypeGemini && strings.HasSuffix(strings.TrimRight(e.BaseURL, "/"), "/openai") {
			e.Type = TypeOpenAI
		}
		cfg.Providers[n] = e
	}
}

func load(path string, getenv func(string) string, ov Overrides) (*Config, error) {
	cfg := &Config{
		Model:         "",
		MaxTokens:     DefaultMaxTokens,
		MaxIterations: DefaultMaxIter,
		Listed:        &ModelLists{},
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		data = dropRetired(data)
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(cfg); err != nil {
			return nil, badf("config %s: %v", path, err)
		}
		// Decode stops after the first value: a stray closing brace, or a
		// second object pasted below the first whose settings would be
		// silently dropped, is as malformed as a missing comma.
		if _, err := dec.Token(); err != io.EOF {
			if err == nil {
				err = fmt.Errorf("unexpected data after the top-level object at offset %d", dec.InputOffset())
			}
			return nil, badf("config %s: %v", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, badf("config %s: %v", path, err)
	}

	setIf := func(dst *string, key string) {
		if v := getenv(key); v != "" {
			*dst = v
		}
	}
	mergeProviders(cfg, getenv)
	for _, n := range cfg.ProviderNames() {
		if h := cfg.Providers[n].SessionAffinityHeader; h != "" && !llm.ValidHeaderName(h) {
			return nil, badf("config %s: providers.%s.session_affinity_header: %q is not a valid HTTP header name", path, n, h)
		}
		switch strings.ToLower(strings.TrimSpace(cfg.Providers[n].Auth)) {
		case "", "api_key", "bearer":
		default:
			return nil, badf("config %s: providers.%s.auth: %q is not one of api_key, bearer", path, n, cfg.Providers[n].Auth)
		}
	}
	// Normalised as cfg.Provider is below, so "OpenRouter" in the file
	// is recognised as the provider the file's model belongs to.
	fileProvider, fileModel := normalizeProviderName(cfg.Provider), cfg.Model
	setIf(&cfg.Provider, "JANETCODE_PROVIDER")
	setIf(&cfg.Model, "JANETCODE_MODEL")
	setIf(&cfg.Effort, "JANETCODE_EFFORT")
	setIf(&cfg.Theme, "JANETCODE_THEME")

	if ov.Provider != "" {
		cfg.Provider = ov.Provider
	}
	if ov.Model != "" {
		cfg.Model = ov.Model
	}
	if ov.Effort != "" {
		cfg.Effort = ov.Effort
	}
	if ov.Theme != "" {
		cfg.Theme = ov.Theme
	}
	if ov.AutoApprove {
		cfg.AutoApprove = true
	}
	pol, err := managed.Load(getenv)
	if err != nil {
		return nil, badf("%v", err)
	}
	if err := applyManaged(cfg, pol, ov); err != nil {
		return nil, err
	}

	cfg.Provider = normalizeProviderName(cfg.Provider)
	if provider, model, ref := OpenCodeModelRef(cfg.Model); ref {
		if (ov.Provider != "" || getenv("JANETCODE_PROVIDER") != "") && cfg.Provider != provider {
			return nil, badf("model %q names provider %q, conflicting with selected provider %q", cfg.Model, provider, cfg.Provider)
		}
		cfg.Provider, cfg.Model = provider, model
	}
	if cfg.Provider == "" {
		cfg.Provider = inferProvider(cfg)
	} else if ov.Provider == "" && getenv("JANETCODE_PROVIDER") == "" {
		// The file names a provider that has no key while another does.
		// The --init template names anthropic; a user who then exports
		// an OpenAI-compatible key must not be told there is no key.
		// A provider chosen on the command line or in the environment
		// is honoured as given, and a local server needs no key.
		if p, ok := cfg.Providers[cfg.Provider]; ok && len(p.Keys()) == 0 && p.NeedsKey() {
			if alt := inferProvider(cfg); alt != cfg.Provider && len(cfg.Providers[alt].Keys()) > 0 {
				cfg.Notes = append(cfg.Notes, fmt.Sprintf("provider %q has no API key; using %q, which has one (--provider %s insists on it)", cfg.Provider, alt, cfg.Provider))
				cfg.Provider = alt
			}
		}
	}
	active, ok := cfg.Providers[cfg.Provider]
	if !ok {
		pre, isPreset := FindPreset(cfg.Provider)
		if !isPreset {
			return nil, badValue(ov.Provider != "", "provider", "unknown provider %q (configured: %s; presets: %s)", cfg.Provider, orNone(cfg.ProviderNames()), presetNames())
		}
		active = Provider{Type: pre.Type, BaseURL: pre.BaseURL}
		cfg.Providers[cfg.Provider] = active
	}
	// A provider chosen on the command line or in the environment brings
	// its own last-used model; the file's top-level model belongs to the
	// file's provider.
	if cfg.Model == "" || (cfg.Provider != fileProvider && cfg.Model == fileModel) {
		if active.Model != "" {
			cfg.Model = active.Model
		}
	}
	// Missing credentials do not stop the load: the interactive first run
	// opens on /connect and needs a configuration that is finished --
	// themes built, limits clamped, the rest of the file validated. It
	// used to return here, so a first run silently had no user themes, no
	// clamped max_tokens, and learned about a malformed hooks or prices
	// section only on the run after the key was set.
	var credErr error
	switch active.Type {
	case "anthropic":
		if cfg.Model == "" {
			cfg.Model = DefaultModel
		}
		if len(active.Keys()) == 0 {
			if cfg.Provider == DefaultProvider {
				// The first thing to try is the one with no file to edit:
				// the TUI and --web both open on a connect form.
				credErr = fmt.Errorf("%w. Either:\n"+
					"  - run janetcode (or janetcode --web) in a terminal and /connect a provider\n"+
					"  - set ANTHROPIC_API_KEY\n"+
					"  - set OPENAI_API_KEY and JANETCODE_MODEL (plus OPENAI_BASE_URL if not OpenAI)\n"+
					"  config file: %s", ErrNoCredentials, path)
			} else {
				credErr = fmt.Errorf("%w for provider %q: run janetcode and /connect to paste one, or set providers.%s.api_key in %s", ErrNoCredentials, cfg.Provider, cfg.Provider, path)
			}
		}
	case TypeOpenAI, TypeGemini, TypeResponses:
		if cfg.Model == "" {
			cfg.Model = defaultProviderModel(cfg.Provider)
		}
		if cfg.Model == "" {
			return nil, badf("provider %q needs a model: pass --model, set JANETCODE_MODEL, or set model in the config file (for example JANETCODE_MODEL=deepseek/deepseek-v4-flash)", cfg.Provider)
		}
		if len(active.Keys()) == 0 && active.NeedsKey() {
			if cfg.Provider == zaiCodingPlan {
				credErr = fmt.Errorf("%w for provider %q: set ZAI_CODING_PLAN_API_KEY or ZAI_API_KEY, or use /connect", ErrNoCredentials, cfg.Provider)
			} else if IsOpenCode(cfg.Provider) {
				key := "OPENCODE_API_KEY or OPENCODE_ZEN_API_KEY"
				if cfg.Provider == "opencode-go" {
					key = "OPENCODE_GO_API_KEY or OPENCODE_API_KEY"
				}
				credErr = fmt.Errorf("%w for provider %q: set %s, or use /connect", ErrNoCredentials, cfg.Provider, key)
			} else if cfg.Provider == "openai" {
				credErr = fmt.Errorf("%w: run janetcode and /connect to paste one, or set OPENAI_API_KEY or providers.openai.api_key in %s", ErrNoCredentials, path)
			} else {
				credErr = fmt.Errorf("%w for provider %q: run janetcode and /connect to paste one, or set providers.%s.api_key in %s", ErrNoCredentials, cfg.Provider, cfg.Provider, path)
			}
		}
	default:
		return nil, badf("provider %q has type %q (want %s)", cfg.Provider, active.Type, strings.Join(Types, ", "))
	}
	if !pol.ProviderAllowed(cfg.Provider, active.Type) {
		return nil, badValue(ov.Provider != "", "provider", "%v", pol.Refusal(fmt.Sprintf("provider %q", cfg.Provider)))
	}
	if !pol.ModelAllowed(cfg.Model) {
		return nil, badValue(ov.Model != "", "model", "%v", pol.Refusal(fmt.Sprintf("model %q", cfg.Model)))
	}
	// The slots and the fallbacks run calls of their own, so they are
	// held to the same list. One the policy forbids is dropped with a
	// note rather than refusing the whole file: a policy that arrives
	// after the user named a strong model must not stop janetcode
	// starting, only stop that model being used.
	for _, n := range SlotNames {
		if f := slotField(cfg, n); strings.TrimSpace(*f) != "" && !pol.ModelAllowed(strings.TrimSpace(*f)) {
			cfg.Notes = append(cfg.Notes, fmt.Sprintf("%s is off: %v", SlotKey(n), pol.Refusal(fmt.Sprintf("model %q", strings.TrimSpace(*f)))))
			*f = ""
		}
	}
	if m := strings.TrimSpace(cfg.ApproverModel); m != "" && !pol.ModelAllowed(m) {
		cfg.Notes = append(cfg.Notes, fmt.Sprintf("approver_model is off: %v", pol.Refusal(fmt.Sprintf("model %q", m))))
		cfg.ApproverModel = ""
	}
	if len(cfg.FallbackModels) > 0 {
		kept := cfg.FallbackModels[:0:0]
		for _, m := range cfg.FallbackModels {
			if !pol.ModelAllowed(strings.TrimSpace(m)) {
				cfg.Notes = append(cfg.Notes, fmt.Sprintf("fallback_models: %v", pol.Refusal(fmt.Sprintf("model %q", m))))
				continue
			}
			kept = append(kept, m)
		}
		cfg.FallbackModels = kept
	}
	if !llm.ValidEffort(cfg.Effort) {
		return nil, badValue(ov.Effort != "", "effort", "invalid effort %q (want %s)", cfg.Effort, llm.EffortList())
	}
	// Build the theme set from the builtins, the config "themes" object and
	// any theme files in <cfgDir>/themes. A bad user theme is a config
	// error, not a silent fallback, and it names the theme and the field.
	userThemes, err := theme.ParseMap(cfg.Themes)
	if err != nil {
		return nil, badf("%s: %v", path, err)
	}
	userThemes, err = theme.LoadDir(filepath.Join(filepath.Dir(path), "themes"), userThemes)
	if err != nil {
		return nil, badf("%s: themes: %v", path, err)
	}
	set, err := theme.Build(userThemes)
	if err != nil {
		return nil, badf("%s: %v", path, err)
	}
	cfg.ThemeSet = set
	switch cfg.Theme {
	case "", "auto", "dark", "light":
	default:
		if !set.Has(cfg.Theme) {
			return nil, badValue(ov.Theme != "", "theme", "unknown theme %q (want auto, dark, light or one of: %s)", cfg.Theme, strings.Join(set.Names(), ", "))
		}
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = DefaultMaxTokens
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = DefaultMaxIter
	}
	if err := cfg.Hooks.Validate(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if cfg.StatusLine == nil {
		cfg.StatusLine, cfg.StatusLineCompat = cfg.StatusLineCompat, nil
	}
	if cfg.StatusLine != nil {
		if err := cfg.StatusLine.Validate(); err != nil {
			return nil, badf("%s: %v", path, err)
		}
	}
	if _, err := cfg.Permissions.Rules(); err != nil {
		return nil, badf("%s: permissions: %v", path, err)
	}
	km, err := keymap.Resolve(cfg.Keybindings)
	if err != nil {
		return nil, badf("%s: %v", path, err)
	}
	cfg.KeyMap = km
	if err := cfg.LSP.Validate(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := cfg.Search.Validate(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := validatePrices(cfg.Prices); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := validateSandbox(cfg.Sandbox); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := cfg.Spend.Validate(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := cfg.Decisions.Validate(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if _, err := cfg.EgressPolicy(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if _, _, err := cfg.AskWaits(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := cfg.ValidateCacheTTL(); err != nil {
		return nil, badf("config %s: %v", path, err)
	}
	if _, err := cfg.CacheWarmEvery(); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	if err := ValidateLanguage(cfg.Language); err != nil {
		return nil, badf("%s: %v", path, err)
	}
	// A file that cannot be used beats credentials that are merely
	// missing: /connect can supply a key, not repair a broken theme.
	return cfg, credErr
}

// applyManaged lays the managed policy over a configuration that already
// holds the file, the environment and the command line: its settings
// replace theirs, a disabled --yolo is refused when it was asked for on
// the command line and switched off when the file asked for it, and a
// forced sandbox profile is the project's. A nil policy changes nothing.
func applyManaged(cfg *Config, pol *managed.Policy, ov Overrides) error {
	cfg.Managed = pol
	if pol == nil {
		return nil
	}
	// Dropped from the policy itself too, so it is not listed as locked.
	for k := range pol.Settings {
		if _, ok := Retired(k); ok {
			delete(pol.Settings, k)
		}
	}
	if len(pol.Settings) > 0 {
		obj, err := json.Marshal(pol.Settings)
		if err != nil {
			return badf("managed policy settings: %v", err)
		}
		dec := json.NewDecoder(strings.NewReader(string(obj)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(cfg); err != nil {
			return badf("managed policy %s: settings: %v", strings.Join(pol.Sources, ", "), err)
		}
	}
	if pol.ModeDisabled(managed.ModeYolo) {
		if ov.AutoApprove {
			return badValue(true, "yolo", "%v", pol.Refusal("--yolo"))
		}
		if cfg.AutoApprove {
			cfg.Notes = append(cfg.Notes, "auto_approve is off: the managed policy disables yolo")
		}
		cfg.AutoApprove = false
	}
	if pol.Sandbox != "" {
		cfg.Sandbox = pol.Sandbox
	}
	return nil
}

// validateSandbox accepts an empty value, "off", or a profile name the
// shell package knows. A typo here would otherwise be discovered as a
// session that quietly is not sandboxed.
func validateSandbox(name string) error {
	if name == "" || name == "off" {
		return nil
	}
	if _, ok := shell.FindProfile(name); !ok {
		return fmt.Errorf("sandbox %q is not a profile (want off, %s)", name, strings.Join(shell.ProfileNames(), ", "))
	}
	return nil
}

// validatePrices rejects a price table that cannot mean what it says. A
// negative rate would make a run appear to earn money, and a price with
// every field zero is almost always a half-finished entry that silently
// reports every turn as free; both are better caught at load than
// discovered in a cost report.
func validatePrices(prices map[string]llm.Price) error {
	for name, p := range prices {
		for _, f := range []struct {
			field string
			v     float64
		}{{"input", p.Input}, {"output", p.Output}, {"cache_read", p.CacheRead}, {"cache_write", p.CacheWrite}} {
			if f.v < 0 {
				return fmt.Errorf("prices[%q].%s is %g: a price per million tokens cannot be negative", name, f.field, f.v)
			}
		}
		if p.Input == 0 && p.Output == 0 && p.CacheRead == 0 && p.CacheWrite == 0 {
			return fmt.Errorf("prices[%q] is all zeroes: remove the entry, or give it the rates per million tokens", name)
		}
	}
	return nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func presetNames() string {
	names := make([]string, len(Presets))
	for i, p := range Presets {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// IntentEnabled reports whether tool calls carry a stated reason.
func (c *Config) IntentEnabled() bool {
	if c.Intent != nil {
		return *c.Intent
	}
	return false
}

// FollowupEnabled reports whether ghost-text next-prompt suggestions run.
func (c *Config) FollowupEnabled() bool {
	return c != nil && c.Followup != nil && *c.Followup
}

// PlanShown reports whether the terminal draws the sticky plan strip:
// on unless the config says false.
func (c *Config) PlanShown() bool {
	return c == nil || c.ShowPlan == nil || *c.ShowPlan
}

// EnvrcEnabled reports whether a trusted project's .envrc is loaded:
// on unless the config says false.
func (c *Config) EnvrcEnabled() bool {
	return c == nil || c.Envrc == nil || *c.Envrc
}

// KeepAwakeEnabled reports whether idle sleep is prevented while a turn
// runs: on unless the config says false.
func (c *Config) KeepAwakeEnabled() bool {
	return c == nil || c.KeepAwake == nil || *c.KeepAwake
}

// ComputerUseEnabled reports whether the Cua Driver MCP server should start.
func (c *Config) ComputerUseEnabled() bool {
	return c != nil && c.ComputerUse != nil && *c.ComputerUse
}

// LeanTools reports whether the search tools are deferred.
func (c *Config) LeanTools() bool {
	if c.LeanTools_ != nil {
		return *c.LeanTools_
	}
	return true
}

// ThinkingShown reports whether the reasoning text should be requested at
// all. When false the provider is asked to omit it: nothing is rendered,
// nothing is billed for it, and the first visible token arrives sooner.
func (c *Config) ThinkingShown() bool {
	if c.ShowThinking != nil {
		return *c.ShowThinking
	}
	return true
}

// ThinkingEnabled reports whether adaptive thinking should be requested.
// Default on; off for Haiku 4.5 and older models that reject it.
func (c *Config) ThinkingEnabled() bool {
	if c.Thinking != nil {
		return *c.Thinking
	}
	m := strings.ToLower(c.Model)
	return !strings.Contains(m, "haiku") && !strings.Contains(m, "claude-3")
}

// EgressConfig is the "egress" block: which hosts a turn may send data
// to, and what happens with any other.
type EgressConfig struct {
	// Default is what happens with a host not in Allow: "allow" (the
	// default: no restriction), "ask" (the call asks, whatever the mode)
	// or "block" (the call is refused).
	Default string `json:"default,omitempty"`
	// Allow lists hosts: "github.com", "*.golang.org" (any subdomain) or
	// ".pypi.org" (the domain and its subdomains).
	Allow []string `json:"allow,omitempty"`
}

// EgressPolicy is the configured policy; nil when none is set.
func (c *Config) EgressPolicy() (*egress.Policy, error) {
	if c == nil || c.Egress == nil {
		return nil, nil
	}
	v, err := egress.ParseVerdict(c.Egress.Default)
	if err != nil {
		return nil, err
	}
	p := &egress.Policy{Default: v, Allow: c.Egress.Allow}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

// CompactionPolicy is one model's compaction settings. Zero fields leave
// the default alone.
type CompactionPolicy struct {
	// Threshold is the token count at which compaction runs for the
	// model, instead of three quarters of its window.
	Threshold int `json:"threshold,omitempty"`
	// MinFloor replaces the smallest threshold the agent honours (system
	// prompt, tools and one tool result). Lower it only for a model
	// whose prompt really is smaller than the estimate.
	MinFloor int `json:"min_floor,omitempty"`
	// LeanContext adds one line to the system prompt telling the model
	// its context window is small, so it prefers targeted reads.
	LeanContext bool `json:"lean_context,omitempty"`
}
