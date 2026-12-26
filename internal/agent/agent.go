// Package agent runs the model/tool loop: send the conversation, execute the
// tool calls the model asks for (subject to permission), feed results back,
// repeat until the model ends its turn.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/xmonader/janetcode/internal/accept"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xmonader/janetcode/internal/depcheck"
	"github.com/xmonader/janetcode/internal/hook"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/localize"
	"github.com/xmonader/janetcode/internal/plan"
	"github.com/xmonader/janetcode/internal/proof"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/spend"
	"github.com/xmonader/janetcode/internal/taint"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
	"github.com/xmonader/janetcode/internal/verify"
)

// Decision is the user's answer to a permission request.
type Decision int

const (
	// Deny rejects this call; the model is told the user refused.
	Deny Decision = iota
	// Allow permits this one call.
	Allow
	// AllowSession permits this call and every later call of the same tool.
	AllowSession
	// AllowAlways permits this call and saves a rule (see perm.Suggest) so
	// matching calls never ask again, in this or any later session.
	AllowAlways
)

// ToolCall is a pending invocation shown to the user for approval.
type ToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
	// Preview describes the effect of the call (a diff for edits). Set once
	// the input is complete, before approval and execution.
	Preview string
	// Warning flags a risky input (destructive shell commands).
	Warning string
	// Source is what made this call ask: "hook" (a repository or
	// pre-tool hook), "rule" (an ask rule), "egress", "taint",
	// "protected" (a protected path) or "tool" (the tool's own guard).
	// Empty when the mode alone asked. The first cause found stands.
	Source string
	// Why is the layer that asked, in plain words, and Stop the concrete
	// way not to be asked next time by that layer (see askwhy.go). Both
	// are set on every call that is put to the user, whatever asked.
	Why  string
	Stop string
	// Intent is the model's own one-line reason for making this call,
	// when the registry asks for one. Shown to the user as it runs.
	Intent string
	// Rule is the permission rule AllowAlways would save for this call
	// (see perm.Suggest), or "" when none can be offered safely — a
	// front-end offers its r key only when it is set. Set only when the
	// call is about to ask.
	Rule string
	// Rungs is the ladder of rules AllowAlways could save for this call,
	// narrowest first (see perm.SuggestLadder), each with its own ledger
	// note; Rule is Rungs[RuleIndex].String(). A front-end may let the
	// user move along it before saving; one rung (or none) means there is
	// nothing to choose and the prompt looks exactly as it always has.
	Rungs []RuleRung
	// RuleIndex is the rung a front-end starts on: the one Suggest
	// proposes, so an answer given without moving saves what it used to.
	RuleIndex int
	// Learned notes that the ledger has seen this call's shape (see
	// perm.Suggest) approved perm.LearnAfter times with no refusal, e.g.
	// "approved 4× before, never refused". Set only when the call is
	// about to ask and nothing else already makes the prompt unusual
	// (see authorize); a front-end may offer it next to the r key.
	Learned string
	// Impact is one line describing the reach of an edit_file or
	// write_file call to an existing file: the symbols its changed lines
	// redefine, how many places reference them, which tests cover them,
	// and which verify commands will run (see package impact). Set only
	// when the call is about to ask (see Agent.Impact); "" when there is
	// nothing to say, which is most non-edit calls and every non-code
	// file.
	Impact string
	// Proposal is the file an edit_file or write_file call would leave
	// behind, for a front-end that lets the user edit it before approving
	// (see EditApprover). Set only when the call is about to ask and the
	// approver can take an edit back; nil otherwise.
	Proposal *Proposal
	// UserEdited says the user replaced the model's change with their own
	// version at the prompt, and that version is what runs. Set once the
	// prompt has been answered.
	UserEdited bool
	// userText is the user's version itself, kept so a write that fails
	// can save it rather than lose it (see keepUserVersion).
	userText string
}

// Proposal is one file as a pending call would leave it.
type Proposal struct {
	// Path is the resolved path the call writes.
	Path string
	// Before is the file's text now ("" for a file not yet there), After
	// what the call would make it.
	Before, After string
}

// RuleRung is one rule the user may choose to save at a permission
// prompt, with the ledger's note about that exact rule.
type RuleRung struct {
	Rule    string
	Learned string
}

// Approver decides whether a mutating tool call may run. Implementations
// block until the user answers; ctx cancellation aborts the turn.
type Approver interface {
	Approve(ctx context.Context, call ToolCall) (Decision, error)
}

// ReasonApprover is an Approver that can also pass the user's reason for a
// denial back to the model, so it can adjust instead of guessing.
type ReasonApprover interface {
	Approver
	ApproveWithReason(ctx context.Context, call ToolCall) (Decision, string, error)
}

// RuleApprover is a ReasonApprover that can also name which rung of the
// call's ladder an AllowAlways answer chose (see ToolCall.Rungs). An
// empty or unknown rule means the default rung, so an approver that does
// not offer the choice need not implement this at all.
type RuleApprover interface {
	ReasonApprover
	ApproveWithRule(ctx context.Context, call ToolCall) (d Decision, reason, rule string, err error)
}

// Approval is everything a permission prompt can say about one call.
type Approval struct {
	Decision Decision
	// Reason and Rule are as ApproveWithRule returns them.
	Reason, Rule string
	// Edited is the user's own version of ToolCall.Proposal.After, to be
	// written in place of the model's; nil when the user did not edit.
	// It is ignored on a call that carried no Proposal and on a denial.
	Edited *string
}

// EditApprover is a RuleApprover that can also let the user edit the
// file a call proposes before approving it (see ToolCall.Proposal). The
// agent offers a Proposal only to an approver that implements this.
type EditApprover interface {
	RuleApprover
	ApproveWithEdit(ctx context.Context, call ToolCall) (Approval, error)
}

// UserEditedNote opens the tool result of a call the user edited before
// approving, so the model does not put its own version back. A first
// wording ("do not re-apply your version") was read by a live model as a
// detour: it saw the request unmet and made its own change again on the
// next call. The user's version is their answer to that part of the
// request, and the note has to say so.
const UserEditedNote = "[The user edited your proposed change before approving it, and the file now holds the user's version instead of yours. Their version is the user's answer for this change: treat this part of the request as done the way the user wants it. Do not change it back or make your version of the change again unless the user asks you to.]"

// DeniedMessage is the tool result the model sees after a denial. The user's
// reason, when given, follows it.
const DeniedMessage = "The user denied permission for this tool call. Ask before retrying or choose another approach."

// CancelledReason is the reason a front-end gives with the denial that
// answers a prompt by cancelling the whole turn. It is not a verdict on the
// call, so the permission ledger does not count it as a refusal.
const CancelledReason = "the user cancelled the turn"

// CancelledMessage is the tool result the model sees for a call whose
// permission prompt was answered by cancelling the turn: not a refusal of
// the call, so none of DeniedMessage's advice about asking before retrying.
const CancelledMessage = "The user cancelled the turn."

// ApproverFunc adapts a function to Approver.
type ApproverFunc func(ctx context.Context, call ToolCall) (Decision, error)

// Approve implements Approver.
func (f ApproverFunc) Approve(ctx context.Context, call ToolCall) (Decision, error) {
	return f(ctx, call)
}

// Agent holds one conversation and the machinery to advance it.
type Agent struct {
	// LiveOutput asks for EvToolOutput while a bash command runs. The
	// front-ends that draw it set it; the others get the events they
	// always got.
	LiveOutput bool

	// admitText is the rendered file-admission section of the system
	// prompt, kept while the admitted entries are unchanged.
	admitTextMu  sync.Mutex
	admitText    string
	admitTextKey string
	admitTextOK  bool

	// modelRouter owns which model each call goes to: the fallback
	// chain and the experimental step router (see router.go). Embedded
	// so its exported fields and methods stay on Agent.
	modelRouter
	// contextManager owns the request context: what fills the window,
	// how big it is believed to be, and what happens when it fills up
	// (see contextmgr.go). Embedded for the same reason.
	contextManager
	// checkpoints owns undo, redo and the provenance record (see
	// checkpoints.go). Embedded for the same reason.
	checkpoints
	// permissions owns what a tool call must satisfy before it runs
	// (see permissions.go). Embedded for the same reason.
	permissions
	logState logState
	// vault numbers what tool output redacts so file edits can restore it.
	vault secretVault
	// turnMonitor watches the running turn: cost, counters, and the
	// three things that notice a turn going wrong (see turnmon.go).
	// Embedded for the same reason.
	turnMonitor
	// turnState is what belongs to the turn in progress and nothing
	// else: whether one is running, what it changed, what is queued for
	// it, its frozen tool list and its event sink (see turnstate.go).
	// Embedded for the same reason.
	turnState
	// pause holds a running turn before its next model call (pause.go).
	pause pauser

	// Model, MaxTokens, Effort, MaxIterations, CompactAt, AutoApprove, AutoEdits,
	// AutoMode, ReadOnly, PlanMode, ProofNotes, Rules and Pins are filled
	// in when the agent is built. Once a turn may be running they change
	// and are read only through settings.go (Settings, UpdateSettings,
	// SetPlanMode, RulesSnapshot, AddRule, PinsSnapshot, Pin), because a
	// front-end changes them while the turn goroutine reads them.
	Provider llm.Provider
	Tools    *tool.Registry
	System   string
	Model    string
	// AdvisorMode is how the harness forces advisor consults:
	// AdvisorOff (the default), AdvisorAlways, or the experimental
	// AdvisorTriggered. See advisorforce.go and advisortrigger.go.
	AdvisorMode string
	// Spend, when set, enforces the persistent daily and monthly caps on
	// every model call this agent makes and records their cost. Nil is
	// off. Children inherit it (see inheritBudget).
	Spend *spend.Guard
	// AdvisorMaxConsults caps forced consults per turn; 0 uses
	// advisorForcedCap.
	AdvisorMaxConsults int
	// TurnStartStyle is what the turn-start consult asks for:
	// TurnStartPlan (empty, the default) or TurnStartOrient. See
	// orient.go; orient runs even with AdvisorMode off.
	TurnStartStyle string
	// LikelyFiles, when set, names the files a request most probably
	// concerns, relative to the returned root, for the orient consult to
	// read. The composition root wires it to the repository map.
	LikelyFiles func(ctx context.Context, request string) (root string, paths []string)
	// VerifyBaseline runs the verify commands at turn start, before the
	// first change, so the gate can tell a failure the turn caused from
	// one that was already there. See baseline.go.
	VerifyBaseline bool
	// KeepAwake asks Awake (when set) to hold idle-sleep prevention for
	// the length of a top-level turn. Only session agents set it; subagents
	// leave it false so each child never starts its own inhibitor.
	KeepAwake bool
	Awake     AwakeKeeper
	// baseline is this turn's pre-edit verification run.
	baseline *baselineRun
	// LocalizeFailures attaches causal patch minimisation and a ranked
	// list of suspicious functions to a red test run that follows a
	// multi-hunk edit. Off by default: it reruns tests. See localize.go.
	LocalizeFailures bool
	// Localize runs one localization; the composition root sets it to
	// internal/localize/tree.Run, which owns the throwaway worktree the
	// loop does not import (the mutation runner's arrangement). Nil
	// leaves LocalizeFailures with nothing to run.
	Localize func(context.Context, localize.Request) localize.Report
	// localized is this turn's localization state.
	localized localizeState
	// ProbeLedger keeps the model's inline checks, classifies them
	// against the pre-edit tree and replays the ones that tell the change
	// apart from the old code at every later gate. See probes.go.
	ProbeLedger bool
	probes      probeLedger
	// TestContrast runs a turn's new and changed tests against the code
	// as it was before the turn. See testcontrast.go.
	TestContrast bool
	// FingerprintDir, when set, runs the behavioural model fingerprint at
	// the start of the session's first turn, keeping references there
	// (fingerprint.go). Empty is off: it is six extra model calls.
	FingerprintDir  string
	fingerprintDone atomic.Bool
	// probeExec and probePreTree stand in for the bash tool and the
	// snapshot export in tests.
	probeExec    func(ctx context.Context, cmd string) probeResult
	probePreTree func(ctx context.Context) string
	// ProbeMemory keeps the ledger's discriminating probes in the
	// repository and replays them in later sessions. See probememory.go.
	ProbeMemory bool
	probeMem    probeMemState
	// probeMemRepoDir stands in for the user's repository in tests.
	probeMemRepoDir string
	// ReadBlame notes on a read_file result the lines an earlier agent
	// turn wrote, and why. See readblame.go.
	ReadBlame      bool
	readBlameCache readBlameState
	// StrongModel is the strong slot of the cheap/default/strong trio
	// (RouteCheap / Model / StrongModel). Empty means there is no tier to
	// escalate to and the cascade cannot fire.
	StrongModel string
	// EscalateAfter is how many verification rounds the session's own
	// model may fail before the rest of the turn moves to StrongModel.
	// Zero is off, which is the default: a cascade changes what a run
	// costs, so it is never on without being asked for.
	EscalateAfter int
	// escalateState is the cascade's per-session state (see escalate.go).
	escalateState escalateState

	// AdvisorModel, when set, is the model advisor consults. Empty uses
	// the session model. The tool itself is deferred.
	AdvisorModel string
	// approver is the approver model and its turn (see approver.go).
	approver approverState
	// Files is the I/O cache shared with subagents. Nil disables it.
	Files *tool.IOCache
	// MaxTokens per model call. Zero lets the provider choose.
	MaxTokens int
	// Effort is the reasoning tier every model call asks for, one of
	// llm.EffortTiers; empty lets the provider choose. It rides on each
	// llm.Request, so /effort changes what the very next call asks for.
	Effort string
	// MaxIterations caps model calls per user turn. Zero means 300 (config.DefaultMaxIter).
	MaxIterations int
	// AutoApprove skips the Approver for every tool.
	AutoApprove bool
	// userYolo, when set, says whether the user chose Allow all. An
	// editing subagent auto-approves its own calls without the user having
	// chosen anything, so it asks its parent instead (exec.go).
	userYolo func() bool
	// away is /afk's state (away.go); a subagent shares its parent's.
	away atomic.Pointer[awayState]
	// calls is told of every tool call's input (callwatch.go); a
	// subagent shares its parent's.
	calls atomic.Pointer[callWatch]
	// AutoEdits skips the Approver for file edits only: write_file and
	// edit_file go through, commands still ask. The natural mode for a
	// refactor, where every edit would be approved anyway.
	AutoEdits bool
	// AutoMode skips the Approver for in-workspace file edits and for
	// shell commands that only read (see shell.SafeRead). Ordinary bash
	// and other mutating tools still ask. Distinct from AutoApprove
	// (everything) and AutoEdits (file tools only). Guard still forces
	// an ask for commands that leave the workspace or touch janetcode's
	// own settings.
	AutoMode bool
	// Off disables named behaviours for ablation runs. The names
	// Switches reports are the list; unknown names are ignored. A
	// switch that is off restores the pre-feature behaviour, not a
	// degraded one: accept and recipe commands refuse, proof does not
	// attach notes, impact and protected-path prompting stay quiet,
	// the permission ladder collapses to Suggest's single rule,
	// routing never leaves Model, undo-about uses keyword overlap
	// instead of the model, and mermaid is drawn as source.
	Off map[string]bool
	// ReasoningChars and ReasoningLast bound the reasoning replayed to
	// OpenAI-compatible providers; see llm.Request. Zero is unbounded.
	// ReasoningReplay sends reasoning back; false drops it (see
	// replayOpenAI).
	ReasoningReplay bool
	// CacheWarm, when positive, keeps the provider's prompt cache alive
	// while a tool call outlasts it: see cachewarm.go. Zero is off.
	CacheWarm time.Duration
	// sigLevel is how much stored thinking a provider refusing its
	// signature has made the session leave out (see sigrecover.go).
	sigLevel int
	warm     cacheWarmState
	// ReplayModels are extra model-id globs that replay reasoning by
	// default (see ReplayModel), from the replay_models setting.
	ReplayModels []string
	// CompactPolicies are per-model compaction overrides keyed by model-id
	// glob, from the compaction_policies setting (see CompactPolicyFor).
	CompactPolicies map[string]CompactPolicy
	// TurnNoteModels and BatchNoteModels are model-id globs that get the
	// turn-ending note in each user turn / the batching line in the system
	// prompt (turn_note_models, batch_note_models). Empty: neither.
	TurnNoteModels  []string
	BatchNoteModels []string
	ReasoningChars  int
	ReasoningLast   int
	// PlanBudget, when positive, is how many characters of reasoning a
	// reply may stream before it writes text or calls a tool; past it the
	// call ends and the model is told to act, up to maxPlanCuts times a
	// turn (planbudget.go).
	PlanBudget int
	// ReasoningCeiling is the most reasoning, in characters, one call may
	// stream before it is cut as a runaway (thinkloop.go). Zero is
	// defaultReasoningCeiling; negative is no ceiling.
	ReasoningCeiling int
	// SpecReview, when set, sends a turn that changed files and passed its
	// checks back once to hold the change against the task (specreview.go).
	SpecReview bool
	// WrapUp, when set, tells a headless turn once to finish after it has
	// spent wrapUpAfter calls checking a change that already passes
	// (wrapup.go).
	WrapUp bool
	// WrapStop, when set, ends a headless turn that is still passing
	// wrapStopAfter calls after the wrap-up note (wrapstop.go).
	WrapStop bool
	// NoEdgeRules leaves out the edge-rules note (edgerules_note.go).
	NoEdgeRules bool
	// Adaptive gates the expensive end-of-turn checks to risky turns (risk.go).
	Adaptive bool
	// TestGuard, when set, refuses the first write to each test file
	// (testguard.go).
	TestGuard   bool
	testGuarded map[string]bool
	// TestLedger, when set, keeps the test-integrity ledger for a turn
	// that changed files and sends it back once on a finding: original
	// tests failing against the code, or a branch on a value only a test
	// holds (testledger.go).
	TestLedger bool
	// ConflictExit, when set, accepts a CONFLICT: line ending a turn as a
	// claim that the task and a test disagree, and ends the turn on it
	// once the cited test is confirmed failing (conflict.go). The prompt
	// line that offers it is the caller's to add (ConflictPrompt).
	ConflictExit bool
	// ScopeJustify asks for a one-line reason after an out-of-scope edit
	// that stated none (scopecontract.go); scopes is the session's
	// scope contract, kept whatever ScopeJustify says.
	ScopeJustify bool
	scopes       scopeLedger
	// ColdPrune trims old tool results at the start of a turn whose prompt
	// cache has expired (coldprune.go).
	ColdPrune bool
	// OutlineReads answers the model's whole-file read of a long source
	// file with an outline of it (outlinereads.go).
	OutlineReads bool
	// learnedImages is a server's stated image limit, imagesOmitted how
	// many images the last request left out, and lastSentModel its model
	// (imagecap.go). Turn goroutine only, but /btw reads the limit, so it
	// is written under featMu.
	learnedImages imageLimit
	imagesOmitted int
	lastSentModel string
	// ContextMeter appends a line with the context size, cost and turn
	// time to every tool step's results (meter.go).
	ContextMeter bool
	// edits holds the context_edit tool's queued edits until the step's
	// tools have all finished (contextedit.go).
	edits    ctxEdits
	conflict *proof.Conflict
	// taint is the session's untrusted-content label (taint.go), shared
	// with the subagents it starts; taintHosts are the hosts the user
	// let a tainted turn reach. canaryHit is the host a planted
	// honeytoken was sent to, once one was.
	taint      *taint.Tracker
	taintMu    sync.Mutex
	taintHosts map[string]bool
	// lastAsk is the call most recently put to the user, for /permissions why.
	lastAsk   atomic.Pointer[ToolCall]
	canaryHit atomic.Pointer[string]
	// DepRegistry, when set, replaces the public registries the
	// dependency check asks (depgate.go); tests use a fake.
	DepRegistry depcheck.Registry
	// Verify, when set, runs the project's definition of done after a turn
	// that changed something. Failures go back to the model before the
	// turn ends, up to verify.MaxRounds times.
	Verify *verify.Runner
	// VerifyUntrusted is set at build time (see main.go) when the
	// project's .janetcode/verify.json defines checks but they are not
	// trusted (see trust.VerifyKey), so Verify itself is left nil.
	// undo_apply.go's reportChecks uses it to say why no checks ran rather
	// than staying silent, without re-reading the trust store itself.
	VerifyUntrusted bool
	// Decisions, when set, is the optional decision provider (TypeSafe's
	// Jev, see internal/jev): typed answers to narrow questions around
	// the loop. It is advisory by contract — every consumer fails open
	// to the pre-feature behaviour on any error, and nothing here can
	// permit, refuse or edit. Off["decisions"] disables the calls
	// without dropping the field.
	Decisions DecisionProvider
	// decisionCircuitSeen keeps the circuit-open notice to one per
	// session. Written and read only from the turn goroutine, which is
	// the only place triageFailure runs.
	decisionCircuitSeen bool
	// DecisionsTriage enables the verify-failure triage consumer. The
	// Decisions field being set only means a client is configured; each
	// consumer is opted into separately (config decisions.triage).
	DecisionsTriage bool
	// DecisionsIntake enables the log-only intake classification of the
	// session's first prompt (config decisions.intake, Phase 3a). It
	// reaches no behaviour: see jevintake.go.
	DecisionsIntake bool
	// DecisionsIntakeRoute enables routing on that classification (config
	// decisions.intake_route): a small read-only first prompt may start on
	// route_cheap. It needs DecisionsIntake to have anything to read, and
	// route_cheap to have anywhere to go. See jevintakeroute.go.
	DecisionsIntakeRoute bool
	// StaleCheckNudge sends a turn back once when its checks passed, it
	// edited afterwards and it then claimed to be done (see
	// TurnOutcome.StaleCheck). Off by default: it changes what a turn
	// does, and every eval baseline here was measured without it.
	StaleCheckNudge bool
	// NumericClaimsNudge sends a turn back once when its answer states a number no measurement backs (numclaim.go).
	NumericClaimsNudge bool
	// DiffFuzz is how many seconds a refactor's changed Go functions are fuzzed against their pre-turn selves; zero is off (difffuzz.go).
	DiffFuzz int
	// EffortControl lets the effort controller set each call's reasoning
	// tier from the turn's own signals, at or below Effort (effortctl.go).
	// Off by default: it changes what every call asks for, and it acts
	// only on a provider whose prompt cache does not key on the tier.
	EffortControl bool
	// SubagentMerge has the harness merge an editing subagent's work
	// back into the project when it finishes, instead of handing the
	// patch to the model to apply: its read-set is validated and its
	// edits merged with whatever changed meanwhile when they commute,
	// and what does not is sent back to the subagent once (see
	// occmerge.go and internal/occ). Off by default: it writes to the
	// project without the model's say, and its repair round is a model
	// call.
	SubagentMerge bool
	// PlanFile has the harness send the user's edits to
	// .janetcode/plan.md to the model between steps (planfile.go). Off
	// by default.
	PlanFile bool
	planfile planfileState
	// DecisionsSessionOutcome enables the session-end outcome
	// classification (config decisions.session_outcome, item 9). It is
	// log-only: nothing in the harness changes because of the answer,
	// though sleep consolidation may read it. See jevoutcome.go.
	DecisionsSessionOutcome bool
	// intakeRoute is what the routing consumer made of the classification.
	// Zero (no route, no reason) whenever routing is off or the answer was
	// late. Written once per session on the turn goroutine, together with
	// the turn number it was made for: a route is good for that turn and
	// no other.
	intakeRoute     IntakeRoute
	intakeRouteTurn int
	// intakeCh carries that classification from the goroutine making the
	// call to the turn goroutine that logs it, and intakeDone says the
	// session has had its one classification. Both are touched only from
	// the turn goroutine.
	intakeCh       chan intakeOutcome
	intakeDone     bool
	intakeDeadline time.Time
	// Root is the directory the session works in. Paths shown to the user
	// and the model by /undo about are relative to it; empty means the
	// process working directory, which is only right for a front-end
	// started in the project (the web UI may not be). It is set once at
	// build time and thereafter only through SetRoot, which /cd calls
	// while a turn may be reading it; read it back with RootDir.
	Root string
	// Workspace is the workspace the file tools run through. The agent reads
	// its file admission policy (see admit.go); nil in a session with none.
	Workspace *tool.Workspace
	// ProofNotes gates the automatic side of internal/proof: when a bash
	// call this session runs looks like `git commit` and HEAD actually
	// moves, evidence for this session's part of that commit is attached
	// as a git note (see proof.go). It does not gate /proof or --proof,
	// which attach on request regardless. Config default is on.
	ProofNotes bool
	// Evidence signs the evidence statement attached beside each proof
	// note (see evidence.go and internal/proof's evidence.go): an in-toto
	// statement of what demonstrated the commit, which `janetcode --proof
	// verify` re-runs. Nil attaches no evidence; the CLI sets a
	// proof.KeySigner over the local key. The "evidence" behaviour turns
	// it off.
	Evidence proof.Signer
	// ReadOnly hides mutating tools from the model and refuses them if
	// called anyway. PlanMode does the same and asks for a plan.
	ReadOnly bool
	PlanMode bool
	// dry is the dry-run state (see dryrun.go), made on first use under
	// dryOnce; a fork uses its UndoOwner's.
	dry     *dryRun
	dryOnce sync.Once
	// Jobs, when set, is polled before each model call so finished
	// background commands are reported to the model as they complete.
	Jobs *tool.Jobs
	// PlanCheck, when set, is given the text the model wrote before a
	// batch of tool calls (its plan) and returns a note about names in
	// it the repository does not have, or "".
	PlanCheck func(ctx context.Context, text string) string
	// Diagnose, when set, is called with the path a file tool just wrote
	// and returns a note (language-server diagnostics) appended to the
	// tool result, or "".
	Diagnose func(ctx context.Context, path string) string
	// ShellChanged, when set, is called in the background after a bash
	// command so language servers learn of files it changed.
	ShellChanged func(ctx context.Context)
	// settingsMu guards the fields Settings mirrors, Rules and Pins: a
	// front-end changes them while the turn goroutine and subagents read
	// them (see settings.go).
	settingsMu sync.Mutex
	// language is the language the model answers in (language.go),
	// guarded by settingsMu.
	language string
	// offToggled holds the switches a front-end flipped mid-session
	// (ToggleOff), guarded by settingsMu. They are kept apart from Off
	// because Off is read without a lock all over the turn loop, and a
	// map written while another goroutine reads it is a race the runtime
	// can kill the process over.
	offToggled map[string]bool
	// featMu guards the feature knobs a front-end changes mid-session --
	// the cascade's round count, the forced advisor, the stale-check
	// nudge, the advisor slot, the decision provider and its consumers.
	// See features.go for the setters and getters that hold it.
	featMu sync.RWMutex
	// Debug, when set, receives a timestamped line per event and model call.
	Debug io.Writer

	// Messages is the conversation history. It is only ever appended to and
	// always ends in a state a provider will accept.
	Messages []llm.Message
	// Price, when set, lets the UI estimate spend for providers that do not
	// report cost.
	Price *llm.Price
	// Log, when set, is the append-only trajectory of this conversation.
	// Resume reconstructs counts by folding it. Nil means in-memory stats only.
	Log          session.Log
	turnN, stepN int
	// turnEnded is whether the running turn has logged its turn/end; a
	// turn that returns without one gets it on the way out, so only a
	// crash leaves a turn open on the log (see durable.go).
	turnEnded atomic.Bool
	// resume, when set, is the turn this one continues: the next turn
	// opens with no new user message (see ContinueInterrupted).
	resume *resumeState
	// dropped is the history's length when the last turn was cancelled
	// with its prompt unanswered, else 0 (see dropped.go).
	dropped int
	// resumeCalls and resumeOf are the continued turn's unanswered calls
	// and its number, between beginTurn and openTurn's recoverCalls.
	resumeCalls []session.PendingCall
	resumeOf    int
	resumeNote  string
	// sessHooks tracks session_start and session_end for this session.
	sessHooks sessionHooks
	// vision is the vision_model slot and the image descriptions it made
	// (see vision.go).
	vision visionState
	// Archive, when set, keeps full tool outputs longer than InlineOutput
	// on disk so the model can page through them with expand_output.
	Archive *Archive
	// Hooks, when set, runs user commands around tool calls, compaction
	// and turn end (see package hook). Nil means no hooks.
	Hooks *hook.Runner
	// PromptSecrets are the values the user chose not to send (see
	// FindSecrets): every message of theirs has them replaced.
	PromptSecrets PromptSecrets
	// NotifyLink, when set, makes a link to this session in a web UI for
	// notification hooks; approval says it should open on the pending
	// approval. It returns "" when no link can be made.
	NotifyLink func(approval bool) string
	// Cron is the session-scoped scheduler; jobs die when the session ends.
	Cron *Cron
	// accept is the /accept mode (see package accept and acceptgate.go),
	// nil until the mode is first used this session.
	accept atomic.Pointer[accept.Mode]
	// Forked is true when this agent is a fork of a parent conversation
	// and must not spawn another fork.
	Forked bool
	// side, on a side conversation, is the request prefix it sends in place
	// of its own (side.go).
	side *sidePrefix
	// saveStep, on a subagent that can be resumed, saves its conversation
	// between steps (see task_resume.go).
	saveStep func()
	// teamGate, on a member of a team, is asked before each model call: it
	// waits while the team is paused. answering is set while the member
	// answers a teammate's question and so may change nothing.
	teamGate func(context.Context) error
	// asked is what the user wrote for the next turn (see AskedBy).
	asked string
	// askedTeam is those words when they ask for a team.
	askedTeam string
	answering atomic.Bool
	// UndoOwner, when set, is the agent whose checkpoints this one's
	// changes belong to. A fork edits the parent's own workspace while
	// having no undo stack of its own: without this, files a background
	// fork wrote were absent from the session's undo manifest and /undo
	// could not put them back. Nil for an ordinary agent.
	UndoOwner *Agent
	// Attempts, on the session agent, is the durable record of subagent
	// attempts (see attempts.go). attemptTag, on a fork, is the attempt its
	// file changes are filed under. orphans are the attempts the previous
	// process left open, found by ReconcileAttempts.
	Attempts   *AttemptStore
	attemptTag string
	orphans    []Attempt
	recovering map[string]bool // orphans ContinueInterrupted is continuing
	// planComments are the remarks the user has left on the plan file and
	// not yet sent (see plancmd.go). The plan itself is never held here:
	// it lives in .janetcode/plan.md and is read back from there.
	planComments plan.Comments
	// diffComments are the remarks on the diff not yet sent
	// (diffcomment.go).
	diffComments []DiffComment
	// Prepare, when set, may add blocks to a user turn before it is sent
	// (skills attach themselves this way). The returned note, if any, is
	// emitted as a notice. It is given the turn's own context: what it
	// does can reach a git command, an index rebuild or an embedding
	// call, and ^C has to stop those with the rest of the turn rather
	// than leave them running on a context of their own.
	Prepare func(ctx context.Context, blocks []llm.Block) ([]llm.Block, string)

	// callIDs is every tool-call id handed out this conversation, so a
	// provider that repeats or omits one cannot collide with it.
	callIDs map[string]bool
	msgMu   sync.Mutex // guards Messages writes against off-turn readers (see MessagesSnapshot)
	// replayed holds, by call id, the input that ran in place of the
	// model's when the user edited a file change at the prompt. Guarded
	// by msgMu; see adoptReplayed.
	replayed map[string]json.RawMessage
}

// beginTurn opens a logged turn whose user message is blocks: it appends
// the message, numbers the turn, logs its start, opens the undo checkpoint
// and resets the per-turn mutation counters. RunBlocks and RunRecipe both
// open their turns here; the caller defers endTurn.
func (a *Agent) beginTurn(ctx context.Context, blocks ...llm.Block) {
	// The checkpoint remembers the conversation as it stood before this
	// turn's prompt, so an undo can take the whole turn out, prompt
	// included; a prompt left behind reads as a request to do it again.
	before := len(a.Messages)
	resume := a.resume
	a.resume = nil
	if resume != nil && !resume.ended {
		// Close the dead turn only once its continuation is actually opening.
		// A failure before this point leaves it available to retry; a second
		// crash during the continuation leaves only the continuation open.
		a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: resume.turn, Reason: session.TurnEndInterrupted})
	}
	merged := false
	if resume == nil {
		merged = a.appendUserBlocks(blocks...)
	}
	a.turnN++
	a.stepN = 0
	a.turnEnded.Store(false)
	if a.turnN == 1 {
		a.recordStart(ctx)
	}
	start := session.Event{Type: session.TypeTurnStart, Turn: a.turnN, Extra: session.TurnLogsEnd}
	if phase, on := a.acceptPhase(); on {
		start.Reason = session.TurnStartAccept + string(phase)
	}
	if resume != nil {
		start.Reason = fmt.Sprintf("resume:%d", resume.turn)
	}
	a.logEvent(start)
	if resume == nil {
		a.logUserMessage(merged)
	} else {
		a.logResumedResults(resume)
	}
	a.cp.beginTurn(a.turnN, before)
	a.turnState.begin()
}

// ErrMaxIterations is returned when a turn exceeds MaxIterations model calls.
var ErrMaxIterations = errors.New("turn exceeded maximum tool iterations")

// ErrOutputLimit stops a turn whose tool arguments repeatedly arrive cut
// off. Retrying the same oversized request cannot safely execute it.
var ErrOutputLimit = errors.New("tool arguments repeatedly hit the output token limit; retry with smaller edits or arguments")

// Run sends userText and drives the loop until the model ends its turn or
// an error occurs. History stays consistent on every return path.
func (a *Agent) Run(ctx context.Context, userText string, emit func(Event)) error {
	return a.RunBlocks(ctx, []llm.Block{{Type: llm.BlockText, Text: userText}}, emit)
}

// RunBlocks is Run for a user turn made of several blocks (text plus
// images).
//
// The loop below is the whole harness in one place: one model call, then
// either the turn ends (finishTurn, which may send it back for another
// call) or its tool calls run (runToolStep). Everything each of those
// needs from the step before it is passed explicitly, and the counters
// that have to survive the iterations live in turnGates, so the loop
// itself holds no state of its own beyond the compaction threshold.
func (a *Agent) RunBlocks(ctx context.Context, blocks []llm.Block, emit func(Event)) (err error) {
	emit = serialize(a.ledgered(a.traced(emit)))
	defer func() {
		if fault := a.persistenceErr(); fault != nil && !errors.Is(err, ErrSessionLog) {
			err = errors.Join(err, fault)
		}
	}()
	if err := a.persistenceErr(); err != nil {
		return err
	}
	if a.Settings().Provider == nil {
		return errors.New("no provider")
	}
	awake := a.keepAwakeStart()
	defer func() { awake() }()
	a.pauseBegin()
	// Registered early, so it runs after the turn has closed.
	defer func() { a.pauseEnd(emit, err) }()
	blocks = a.PromptSecrets.applyBlocks(blocks)
	ctx, endEgress := a.egressTurn(ctx, blocks)
	ctx = a.taintTurn(ctx)
	a.fingerprintSession(ctx, emit)
	defer endEgress()
	// A continuation has no prompt of its own: the prompt hooks saw the
	// dead turn's, and nothing new is submitted.
	if a.resume == nil {
		blocks, err = a.promptHooks(ctx, blocks, emit)
		if err != nil {
			return err
		}
	}
	defer func() { a.turnEndHooks(ctx, err) }()
	maxIter := a.openTurn(ctx, blocks, emit)
	turnBegan, pausedBefore := time.Now(), a.PausedTotal()
	defer func() { a.stats.turnTook(time.Since(turnBegan) - (a.PausedTotal() - pausedBefore)) }()
	defer a.endTurn(ctx)
	defer a.endBaseline()
	// Every way out of a turn but a crash leaves a turn/end on the log,
	// so a turn left open there is one the session died in (durable.go).
	defer func() {
		if a.turnEnded.Load() {
			return
		}
		reason := "error"
		switch {
		case errors.Is(err, context.Canceled):
			reason = "cancelled"
			a.dropped = a.unansweredPrompt()
		case errors.Is(err, ErrMaxIterations):
			reason = "max-iterations"
		case err != nil:
			reason = "error: " + textfmt.TruncateTo(err.Error(), 200)
		}
		// An interrupt is left alone: the person who pressed it is there,
		// and the next turn usually carries on with the same work.
		if err != nil && !errors.Is(err, context.Canceled) {
			a.recordCutShort(err, emit)
		}
		a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: a.turnN, Reason: reason})
	}()
	// Collected here, after the turn's work and before the turn closes:
	// by now the first model call has long outlived the decision call's
	// deadline, and an answer that still has not arrived is dropped
	// rather than waited for.
	defer a.drainIntake()
	// A note typed with ctrl+s reaches the model before the turn's next
	// call. A turn that ends with its final answer has no next call, so
	// the note stays queued for the turn after this one. Say so, rather
	// than letting the user watch what they typed disappear.
	defer func() {
		if n := a.pendingSteer(); n > 0 {
			emit(Event{Kind: EvNotice, Text: fmt.Sprintf(
				"%d steering note(s) arrived after the turn's last model call; they go with your next message",
				n)})
		}
	}()

	compactAt := a.raiseCompactFloor(emit)
	// A cascade is per turn: the next request starts on the cheap tier
	// again, which is the whole point of letting it try first.
	a.endTurnEscalation()
	defer a.endTurnEscalation()
	var gates turnGates
	for iter := 0; iter < maxIter; iter++ {
		if err := a.persistenceErr(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Before anything that talks to a model: compaction does too.
		if err := a.holdIfPaused(ctx, emit, &awake); err != nil {
			return err
		}
		if a.teamGate != nil {
			if err := a.teamGate(ctx); err != nil {
				return err
			}
		}
		a.escalateNearCap(iter, maxIter, emit)
		// Before the estimate below, so compaction sees what the model
		// removed. A context_edit call re-run on resume queued its edits
		// outside any step; they apply here too.
		if n := a.applyContextEdits(); n > 0 {
			emit(Event{Kind: EvNotice, Text: fmt.Sprintf("the model shortened %d earlier tool result(s) in its context", n)})
		}
		// Recomputed every step: it also publishes the estimate the status
		// bar reads while the turn runs.
		if err := a.maybeCompact(ctx, compactAt, emit); err != nil {
			return err
		}
		if a.healEmptyReplies() {
			a.syncSurface()
		}
		a.checkIntegrity(emit)
		a.reportJobs(emit)
		a.reportForks(emit)
		a.planfileCheck(emit)
		a.deliverSteering(ctx, emit)
		// Every call so far has its result here, so what is saved of a
		// subagent is a history a provider accepts.
		if a.saveStep != nil {
			a.saveStep()
		}
		a.stepN++
		a.logEvent(session.Event{Type: session.TypeStepStart, Turn: a.turnN, Step: a.stepN})
		resp, err := a.callStep(ctx, &compactAt, emit)
		if err != nil && llm.IsToolCallRejected(err) && ctx.Err() == nil && gates.rejectedCalls < maxRejectedCalls {
			// The provider refused a malformed call before relaying it.
			// Resending the same request reproduces it: tell the model.
			gates.rejectedCalls++
			a.stats.rejected()
			emit(Event{Kind: EvNotice, Text: "the provider rejected the model's tool call; asking the model to call it again"})
			a.appendHarnessText(rejectedCallNote(err, a.toolNames()))
			continue
		}
		if err != nil && thinkRunaway(err) && ctx.Err() == nil {
			retry, stop := a.reasoningRunaway(err, &gates, emit)
			if retry {
				continue
			}
			return stop
		}
		if err != nil && imageRefusal(err) && ctx.Err() == nil && a.learnImageLimit(err) {
			// Over the server's image count: send fewer old ones.
			emit(Event{Kind: EvNotice, Text: "the provider takes fewer images in one request; the step is retried with the oldest left out"})
			continue
		}
		if err != nil && imageRefusal(err) && ctx.Err() == nil && gates.imageRefusals < maxImageRefusals && a.dropRefusedImages(err) {
			// The refusal may be over an image in the user's message, which
			// would fail every later turn the same way.
			gates.imageRefusals++
			emit(Event{Kind: EvNotice, Text: "the provider rejected the request; the attached image was replaced with a note and the step is retried"})
			continue
		}
		if err != nil {
			err = llm.AsToolCallRejected(err)
			// Nothing appended: the trailing user message stays and the next
			// Run merges into it.
			return err
		}
		repeatNote, err := a.recordReply(resp, emit)
		if err != nil {
			a.closeOnLimit(ctx, err, emit)
			return err
		}
		a.noteCut(resp)
		a.noteEffort(replyEffortSignal(resp, a.planCutNow))
		if a.refuseTruncatedCalls(resp, emit) {
			gates.truncatedReplies++
			if gates.truncatedReplies > maxCutReplies {
				return ErrOutputLimit
			}
			continue
		}
		if resp.StopReason != llm.StopToolUse {
			// A reply can carry tool calls and still stop for another
			// reason (a refusal mid-call, a paused turn). They are not
			// run, but they are in the history and must be answered, or
			// the next request is refused for an unpaired tool_use.
			a.answerUnrun(resp.Message.ToolUses(), fmt.Sprintf("the reply stopped (%s) instead of asking for tools", resp.StopReason), emit)
			if a.continueCutReply(resp, &gates, emit) {
				continue
			}
			if a.finishTurn(ctx, resp, &gates, emit) {
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		if len(resp.Message.ToolUses()) == 0 {
			// A malformed tool-use stop still owes the same completion
			// checks as a normal text response.
			resp.StopReason = llm.StopEndTurn
			if a.finishTurn(ctx, resp, &gates, emit) {
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		if done, err := a.runToolStep(ctx, resp, repeatNote, emit); done || err != nil {
			a.closeOnLimit(ctx, err, emit)
			return err
		}
	}
	a.closeOnLimit(ctx, ErrMaxIterations, emit)
	return ErrMaxIterations
}

// turnGates is the state the turn loop has to carry across its
// iterations: how many times each gate has already sent the model back,
// so none of them can send it back for ever.
type turnGates struct {
	stops, needs, corrections int
	verify, accept            gateState
	probes                    probeGateState
	acceptNudged, todoNudged  bool
	diagRounds, cutReplies    int
	rejectedCalls             int
	imageRefusals             int
	truncatedReplies          int
	reasoningLoops            int
	specReviewed              bool
	edgeNoted                 bool
	ledger                    ledgerState
	difffuzz                  difffuzzGateState
	contrast                  contrastState
	// conflicted: the turn ended on a confirmed CONFLICT, past the gates
	// that would send it back to make the cited test pass.
	conflicted, conflictNudged bool
}

// openTurn is everything that has to happen once, before the first model
// call: the turn is counted, the preparation hooks attach what they
// attach, the turn is opened on the log and the undo checkpoint, and the
// per-turn watchers are reset. It returns the iteration ceiling.
func (a *Agent) openTurn(ctx context.Context, blocks []llm.Block, emit func(Event)) int {
	a.stats.turn()
	a.startTurn()
	a.openApproverTurn()
	// First, so the checks run beside everything else that prepares the
	// turn; nothing has changed the tree yet.
	a.startBaseline(ctx)
	a.resetDiagnostics()
	a.outBoost = 0
	a.planCuts, a.planCutNow = 0, false
	a.thinkLowNext = false
	a.pl.startTurn()
	a.effort.start(a.Settings().Effort)
	a.reviewSteps = -1
	a.wrap = wrapState{}
	a.wrapStop = wrapStopState{}
	a.conflict = nil
	a.tools = nil // pick up any tool that registered since the last turn
	a.coach.noSyntax = a.Off["syntax"]
	a.coach.noTestHint = a.Off["testhint"]
	if a.Tools == nil {
		a.Tools = tool.NewRegistry()
	}
	maxIter := a.Settings().MaxIterations
	if maxIter <= 0 {
		maxIter = 300
	}
	// Fired before Prepare so the classification runs beside the turn's
	// preparation rather than after it, and collected at the end of the
	// turn: the turn never waits on it.
	if a.turnN == 0 {
		a.startIntake(ctx, firstText(blocks))
	}
	if a.resume == nil {
		blocks = a.prepareBlocks(ctx, blocks, emit)
		blocks = a.withTurnNote(blocks)
		blocks = a.withTeamNote(blocks)
		a.coldPrune(time.Now(), emit)
	}
	a.beginTurn(ctx, blocks...)
	a.recoverCalls(ctx, emit)
	// The first forced consult, after the request is in the history so
	// the advisor sees the same transcript the executor will.
	a.adviseAtTurnStart(ctx, firstText(blocks), emit)
	a.loops.reset()
	a.trig.reset()
	// A stop the detector called in a step that then ended on an error
	// was never consumed; it belongs to that turn, not this one.
	a.stuck = false
	a.turnStart, a.warned = time.Now(), false
	a.modelRouter.newTurn()
	a.integ.userText = firstText(blocks)
	// Last, so the classification has had the whole of Prepare to arrive
	// and the wait below is usually no wait at all. With the routing
	// consumer off this returns immediately and nothing is collected.
	a.awaitIntakeRouting(ctx)
	return maxIter
}

// firstText is the turn's user text: the first non-empty text block,
// ignoring the images a multimodal turn carries beside it.
func firstText(blocks []llm.Block) string {
	for _, b := range blocks {
		if b.Type == llm.BlockText && b.Text != "" {
			return b.Text
		}
	}
	return ""
}

// prepareBlocks runs the Prepare hook over the turn's blocks — skills,
// memory and the repository map attach themselves there — and drops
// anything it attached that is already in the context word for word.
func (a *Agent) prepareBlocks(ctx context.Context, blocks []llm.Block, emit func(Event)) []llm.Block {
	if a.Prepare == nil {
		return blocks
	}
	own := len(blocks)
	a.retainInjected() // the skills it matches may have left the history
	blocks, note := a.Prepare(ctx, blocks)
	blocks, repeated := a.dropRepeatedAttachments(blocks, own)
	if note != "" {
		emit(Event{Kind: EvNotice, Text: note})
	}
	if repeated > 0 {
		emit(Event{Kind: EvNotice, Text: fmt.Sprintf(
			"%s of attachment was already in the context word for word and was not sent again", textfmt.Tokens(repeated))})
	}
	return blocks
}

// callStep makes the step's model call, recovering once from a context
// overflow the token estimate did not see coming: the history is
// summarised and the call retried, and when the provider's error names
// the model's real limit, compactAt comes down for the rest of the
// session.
// callRetryingStall is a.call, made again up to StallRetries times when
// the stream watchdog ended it. The provider has already retried inside
// its own bounds; this is the agent's second chance, for runs (subagents)
// where failing discards work the parent paid for.
func (a *Agent) callRetryingStall(ctx context.Context, emit func(Event)) (*llm.Response, error) {
	streamed, track := streamedAny(emit)
	resp, err := a.call(ctx, track)
	for n := 0; n < a.StallRetries && errors.Is(err, llm.ErrStreamWatchdog) && ctx.Err() == nil; n++ {
		if *streamed {
			emit(Event{Kind: EvDiscard})
			*streamed = false
		}
		emit(Event{Kind: EvNotice, Text: "the model stopped sending; asking again"})
		resp, err = a.call(ctx, track)
	}
	return resp, err
}

func (a *Agent) callStep(ctx context.Context, compactAt *int, emit func(Event)) (*llm.Response, error) {
	resp, err := a.callRetryingStall(ctx, emit)
	// A request whose input fits but leaves no room for max_tokens is sent
	// again with less of it: the history is fine as it is.
	if err != nil && ctx.Err() == nil && a.fitOutput(err, a.lastSentModel, emit) {
		first := err
		resp, err = a.call(ctx, emit)
		if err != nil && ctx.Err() == nil && !isContextOverflow(err) && isBadRequest(err) {
			// The smaller limit is refused for something else (a server
			// that needs more for reasoning): compact, as before.
			a.outRoom = outputRoom{}
			err = first
		}
	}
	// A raised output limit the server refuses goes back to the configured
	// one, which it has always accepted, rather than ending the turn.
	var se llm.StatusError
	if err != nil && a.outBoost > 0 && errors.As(err, &se) && se.HTTPStatus() == 400 {
		a.outBoost = 0
		resp, err = a.call(ctx, emit)
	}
	// A provider that refuses the signature of stored thinking gets the
	// history without it, at most once per level (see sigrecover.go).
	for n := 0; n < 2 && err != nil && ctx.Err() == nil && a.recoverSignature(err, emit); n++ {
		resp, err = a.call(ctx, emit)
	}
	if err == nil || !isContextOverflow(err) || *compactAt <= 0 {
		return resp, err
	}
	if w := windowFromError(err); w > 0 && w*3/4 < *compactAt {
		*compactAt = w * 3 / 4
		a.UpdateSettings(func(s *Settings) { s.CompactAt = *compactAt })
	}
	a.pl.overflow = true
	cerr := a.Compact(ctx, emit)
	a.pl.overflow = false
	if cerr != nil && !errors.Is(cerr, ErrNothingToCompact) {
		return nil, fmt.Errorf("%w (compaction also failed: %v)", err, cerr)
	}
	return a.call(ctx, emit)
}

// recordReply puts the model's reply into the conversation and asks the
// two questions that can end the turn before its tool calls are even
// looked at: has the spend ceiling been reached, and is the model writing
// the same message over and over. The note it returns rides with this
// step's tool results, because nothing may come between a tool call and
// its answer.
func (a *Agent) recordReply(resp *llm.Response, emit func(Event)) (repeatNote string, err error) {
	// A model that wrote its call as prose meant to call the tool;
	// reading it back costs nothing and saves the turn.
	a.recoverToolCalls(resp, emit)
	// Every call gets an id of its own, whatever the server numbered
	// it: the transcript, the permission prompt and the log all key
	// by it. The reply still goes back under the server's own id.
	if a.callIDs == nil {
		// The first reply of this agent: the history it was given
		// before it — a --resume, a fork's inheritance — counts.
		a.callIDs = map[string]bool{}
		noteCallIDs(a.Messages, a.callIDs)
	}
	normalizeCallIDs(&resp.Message, a.callIDs, a.turnN, a.stepN)
	a.lastInputTokens = resp.Usage.InputTokens + resp.Usage.CacheReadTokens + resp.Usage.CacheWriteTokens
	a.lastInputMsgs = len(a.Messages)
	a.appendMessage(resp.Message)
	a.integ.lastLen = len(a.Messages)
	// The assistant event below carries this usage, so it is counted
	// without a usage event of its own.
	a.countUsage(a.lastCallModel, resp.Usage)
	msg := resp.Message
	u := resp.Usage
	served, mismatch := a.servedForLog()
	a.logEvent(session.Event{Type: session.TypeAssistant, Turn: a.turnN, Step: a.stepN, Surface: true,
		Message: &msg, Usage: &u, Model: a.lastCallModel, Served: served, Mismatch: mismatch,
		Slot: a.lastCallSlot, Provider: a.lastCallProvider, Route: a.lastCallRoute, RouteWhy: a.lastCallWhy,
		TTFTMs: a.lastTTFT.Milliseconds(), DecodeMs: a.lastDecode.Milliseconds(), Effort: a.lastCallEffort})
	emit(Event{Kind: EvTextBlockDone})
	if err := a.persistenceErr(); err != nil {
		a.answerUnrun(resp.Message.ToolUses(), "session persistence failed", emit)
		return "", err
	}
	// The ceiling is asked about here, while the call just paid for
	// is in the totals and before its tools are run.
	if spent, over := a.overBudget(); over {
		return "", a.stopForBudget(spent, resp.Message.ToolUses(), emit)
	}
	if used, over := a.overToolLimit(resp.Message.ToolUses()); over {
		return "", a.stopForToolLimit(used, resp.Message.ToolUses(), emit)
	}
	// A model that keeps writing the same message has stopped reading
	// its own results; the ladder is the same as for a repeated call.
	// A reply the plan budget cut carries its reasoning's tail as text
	// (planbudget.go): the harness's doing, not the model repeating itself.
	if a.Off["loops"] || a.planCutNow {
		return "", nil
	}
	a.loopMu.Lock()
	note, stop := a.loops.recordText(resp.Message.Text())
	a.loopMu.Unlock()
	if stop {
		// The notice is logged by the ledger wrapper around emit.
		// The reply is in the history already, and its calls are
		// answered or the next turn cannot be sent.
		a.answerUnrun(resp.Message.ToolUses(), "the turn stopped because the model kept repeating itself", emit)
		emit(Event{Kind: EvNotice, Text: "turn stopped: " + a.loops.reason})
		a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: a.turnN, Reason: "stuck"})
		return "", ErrStuck
	}
	if note != "" {
		a.stepRoute.taint("a loop nudge fired this turn")
	}
	return note, nil
}

// refuseTruncatedCalls answers, without running, the tool calls of a
// response cut off at the output limit: their arguments may have been
// truncated mid-JSON and then repaired into something that parses and
// validates but is missing content — a half-written file reported as a
// success. Each gets a result, so the history stays paired and the model
// knows to reissue them. It reports whether it did so, in which case the
// step is over.
func (a *Agent) refuseTruncatedCalls(resp *llm.Response, emit func(Event)) bool {
	if resp.StopReason != llm.StopMaxTokens {
		return false
	}
	uses := resp.Message.ToolUses()
	if len(uses) == 0 {
		return false
	}
	results := make([]llm.Block, 0, len(uses))
	for _, u := range uses {
		call := ToolCall{ID: u.ID, Name: u.Name, Input: u.Input}
		msg := fmt.Sprintf("%s was not run: the response hit the output token limit, so its arguments may be cut short. Reissue it with complete arguments, and make them smaller if they were long.", u.Name)
		results = append(results, llm.ToolResult(replyID(u), msg, true))
		emit(Event{Kind: EvToolResult, Call: &call, Output: msg, IsError: true})
		a.logEvent(session.Event{Type: session.TypeToolResult, CallID: u.ID, Name: u.Name, Arguments: string(u.Input), Output: msg, IsError: true})
	}
	tr := llm.ToolResultMessage(results...)
	a.appendMessage(tr)
	a.logEvent(session.Event{Type: session.TypeToolResult, Turn: a.turnN, Step: a.stepN, Surface: true, Message: &tr})
	a.logEvent(session.Event{Type: session.TypeStepEnd, Turn: a.turnN, Step: a.stepN})
	a.stepRoute.prevMechanical = false
	return true
}

// maxOutputBoost is the most the output limit grows to within a turn.
const maxOutputBoost = 65536

// maxTokens is the output limit for the next call: the configured one,
// doubled for each reply of this turn that hit it, up to maxOutputBoost. A
// reply cut at the limit is thrown away — its tool calls are refused as
// possibly truncated, its plan is written again — so the call after it
// gets room to finish. The provider clamps to what the model serves.
func (a *Agent) maxTokens() int {
	m := a.Settings().MaxTokens
	if m <= 0 {
		return m
	}
	for i := 0; i < a.outBoost && m < maxOutputBoost; i++ {
		m *= 2
	}
	return min(m, max(maxOutputBoost, a.Settings().MaxTokens))
}

// noteCut grows the output limit for the rest of the turn after a reply
// that hit it.
func (a *Agent) noteCut(resp *llm.Response) {
	if a.planCutNow {
		// Not the output limit: the plan budget ended it (planbudget.go).
		return
	}
	if resp.StopReason == llm.StopMaxTokens && a.maxTokens() < maxOutputBoost {
		a.outBoost++
	}
}

// maxCutReplies bounds how often one turn is sent back for a reply the
// output limit cut off.
const maxCutReplies = 2

// continueCutReply sends the model back when its reply hit the output
// limit without calling a tool. Such a reply is not an answer: usually the
// model spent the whole budget planning in its reasoning (a whole small
// repository in view invites designing everything up front), and ending
// the turn there reported an empty result as a success. It reports whether
// the turn goes on.
func (a *Agent) continueCutReply(resp *llm.Response, g *turnGates, emit func(Event)) bool {
	if a.planCutNow {
		// The plan budget's cuts have a bound of their own.
		a.planCutNow = false
		emit(Event{Kind: EvNotice, Text: "the reply reasoned past the plan budget before it acted; asking the model to act"})
		a.appendHarnessText(planBudgetNudge)
		return true
	}
	if len(resp.Message.ToolUses()) > 0 || g.cutReplies >= maxCutReplies {
		return false
	}
	if resp.StopReason == llm.StopOther {
		// The provider ended the reply for a reason of its own: Kimi on
		// ai02 stops a stream it judges repetitive with finish "repeat",
		// and twice in ~300 effbench runs that ended the turn after one
		// call with nothing done.
		g.cutReplies++
		emit(Event{Kind: EvNotice, Text: "the provider stopped the reply before it acted; asking the model to go on"})
		a.appendHarnessText("[harness] Your last reply was stopped by the provider before it called a tool or finished. Take the next step now with a tool call and keep your reasoning short.")
		return true
	}
	if resp.StopReason != llm.StopMaxTokens {
		return false
	}
	g.cutReplies++
	emit(Event{Kind: EvNotice, Text: "the reply hit the output limit before it acted; asking the model to go on"})
	a.appendHarnessText("[harness] Your last reply was cut off at the output token limit before it called a tool or finished. If you were planning, stop: take the next step now with a tool call and keep your reasoning short. If you were writing the answer, continue from where it stopped.")
	return true
}

// finishTurn runs the gates a model that says it is done has to get past:
// an unanswered need, the stop hook, acceptance capture, the project's
// checks, the acceptance checks, the verdict on what the turn actually
// demonstrated, and the goal comparison that can put a bad round back.
// Any of them may send the model back for another call, which is what a
// false result means. True means the turn is over and RunBlocks returns.
func (a *Agent) finishTurn(ctx context.Context, resp *llm.Response, g *turnGates, emit func(Event)) bool {
	if ctx.Err() != nil {
		return false
	}
	// The model ended its turn instead of making tool calls: not the
	// mechanical streak the router looks for, whatever sends it back for
	// another call below.
	a.stepRoute.prevMechanical = false
	if a.faultNeeds(resp.Message.Text(), &g.needs, emit) {
		return false
	}
	if a.stopHook(ctx, resp.Message.Text(), &g.stops, emit) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if a.acceptCapture(resp.Message.Text(), &g.acceptNudged, emit) {
		return false
	}
	if a.openTodoGate(resp.Message.Text(), &g.todoNudged, emit) {
		return false
	}
	if a.diagnosticsGate(&g.diagRounds, emit) {
		return false
	}
	// Before the checks: a confirmed CONFLICT ends the turn with the
	// cited test red, and the gates below would send it back to make
	// that test pass by whatever means.
	if a.conflictGate(ctx, resp.Message.Text(), g, emit) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && !a.Off["verify"] && a.verifyGate(ctx, &g.verify, emit) {
		a.stepRoute.taint("a verification check failed and was sent back")
		a.noteEffort(effortTrouble)
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && a.probeGate(ctx, &g.probes, emit) {
		a.stepRoute.taint("a probe the model had passed failed and was sent back")
		a.noteEffort(effortTrouble)
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && a.acceptVerifyGate(ctx, &g.accept, emit) {
		a.stepRoute.taint("an acceptance check failed and was sent back")
		a.noteEffort(effortTrouble)
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && a.testLedgerGate(ctx, &g.ledger, emit) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && a.diffFuzzGate(ctx, &g.difffuzz, emit) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if !g.conflicted && a.testContrastGate(ctx, &g.contrast, emit) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	// What the turn actually demonstrated, decided from what the harness
	// watched rather than from what was written. A claim the turn does
	// not support is put back to the model once.
	outcome := a.Outcome()
	if !g.conflicted && !a.Off["verdict"] && outcome.Overclaimed() && g.corrections == 0 {
		g.corrections++
		emit(Event{Kind: EvNotice, Text: "the answer claims more than this turn shows: " + outcome.OverclaimWhy()})
		a.appendHarnessText(outcome.Correction())
		return false
	}
	if a.numclaimGate(resp.Message.Text(), g, emit) {
		return false
	}
	if !g.conflicted && a.specReview(outcome, &g.specReviewed, emit) {
		return false
	}
	if !g.conflicted && a.edgeRulesGate(outcome, &g.edgeNoted, emit) {
		return false
	}
	if g.specReviewed {
		a.noteReviewClaims(resp.Message.Text(), emit)
	}
	a.logOutcome(outcome)
	// A goal closed in a turn whose checks came back red is put back to
	// active, once, so the loop answers for the red rather than stopping
	// beside it.
	a.ReopenCompletedGoal(outcome, emit)
	if a.keepOrRevert(ctx, outcome, emit) {
		a.stepRoute.taint("a goal round was reverted because it made things worse")
		return false
	}
	a.refreshProofNotes(ctx, emit)
	if ctx.Err() != nil {
		return false
	}
	if !a.Off["verdict"] && outcome.Verdict != VerdictNoChanges {
		emit(verdictEvent(outcome))
	}
	a.capturePlan(resp.Message.Text(), emit)
	if ctx.Err() != nil {
		return false
	}
	a.logEvent(session.Event{Type: session.TypeStepEnd, Turn: a.turnN, Step: a.stepN})
	a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: a.turnN, Reason: string(resp.StopReason)})
	emit(Event{Kind: EvTurnDone, Usage: a.TurnUsage(), StopReason: resp.StopReason})
	return true
}

// runToolStep runs the step's tool calls and appends their results, with
// the notes this step owes the model attached to the last of them. done
// says the turn is over: because the provider asked for tools and sent
// none, because the loop detector gave up, because the spend ceiling was
// reached, or because err ended it.
func (a *Agent) runToolStep(ctx context.Context, resp *llm.Response, repeatNote string, emit func(Event)) (done bool, err error) {
	uses := resp.Message.ToolUses()
	planNote := ""
	if a.PlanCheck != nil && !a.Off["plan"] {
		if text := strings.TrimSpace(resp.Message.Text()); text != "" {
			planNote = a.PlanCheck(ctx, text)
		}
	}
	stopWarm := a.startCacheWarm(ctx)
	results, images, runErr := a.executeAll(ctx, uses, emit)
	stopWarm()
	a.planfileRan(uses)
	a.adoptReplayed()
	wrapWasFired := a.wrap.fired
	wrapNote := a.wrapUpNote(uses, results)
	a.dedupReads(a.Messages, uses, results)
	// Stand-ins past the fourth are dropped from the history below, after
	// the step's notes are attached; extra is what those notes add.
	var folded map[string]bool
	var foldNote, lastOrig string
	if !a.Off["readdedup"] {
		folded, foldNote = foldStandIns(uses, results, standInsKept)
		if len(results) > 0 {
			lastOrig = results[len(results)-1].Text
		}
	}
	a.stepRoute.prevMechanical = allMechanicalStep(uses, results)
	if note, _ := a.collectDiagnostics(0); note != "" && len(results) > 0 {
		results[len(results)-1].Text += "\n\n" + note
		emit(Event{Kind: EvNotice, Text: "diagnostics: " + firstLine(note)})
	}
	if repeatNote != "" && len(results) > 0 {
		results[len(results)-1].Text += repeatNote
		emit(Event{Kind: EvNotice, Text: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(repeatNote), "[harness]"))})
	}
	if planNote != "" && len(results) > 0 {
		results[len(results)-1].Text += "\n\n[harness] " + planNote
		emit(Event{Kind: EvNotice, Text: planNote})
	}
	if a.burstRan > 0 && len(results) > 0 {
		results[len(results)-1].Text += "\n\n" + burstNote(a.burstRan, a.burstRepeat)
		emit(Event{Kind: EvNotice, Text: fmt.Sprintf("the reply kept starting tool calls; ran its first %d and dropped the rest", a.burstRan)})
	}
	a.burstRan, a.burstRepeat = 0, false
	if note := a.planCarryNote(resp); note != "" && len(results) > 0 {
		results[len(results)-1].Text += "\n\n" + note
		emit(Event{Kind: EvNotice, Text: "a large plan was just written; asking the model to re-read the brief before the next file"})
	}
	if note := a.reviewStepNote(); note != "" && len(results) > 0 {
		results[len(results)-1].Text += "\n\n" + note
		emit(Event{Kind: EvNotice, Text: "the review has used its calls; asking the model to wrap up"})
	}
	if wrapNote != "" && len(results) > 0 && a.reviewSteps < 0 {
		results[len(results)-1].Text += "\n\n" + wrapNote
		a.wrap.fired = true
		emit(Event{Kind: EvNotice, Text: "the change passes and has been checked for a while; asking the model to finish"})
	}
	if a.EffortControlOn() {
		a.noteEffort(stepEffortSignal(uses, results, a.effort.edited))
	}
	if len(folded) > 0 {
		extra := strings.TrimPrefix(results[len(results)-1].Text, lastOrig)
		results = withoutDropped(results, folded, foldNote, extra)
		a.dropCalls(folded)
		emit(Event{Kind: EvNotice, Text: fmt.Sprintf("%d repeated call(s) of this step were left out of the history", len(folded))})
	}
	tr := llm.ToolResultMessage(results...)
	tr.Blocks = append(tr.Blocks, images...)
	a.appendMeter(&tr)
	a.appendMessage(tr)
	a.logEvent(session.Event{Type: session.TypeToolResult, Turn: a.turnN, Step: a.stepN, Surface: true, Message: &tr})
	a.logEvent(session.Event{Type: session.TypeStepEnd, Turn: a.turnN, Step: a.stepN})
	if runErr != nil {
		return true, runErr
	}
	if a.stuck {
		a.stuck = false
		emit(Event{Kind: EvNotice, Text: "turn stopped: " + a.loops.reason})
		a.logEvent(session.Event{Type: session.TypeTurnEnd, Turn: a.turnN, Reason: "stuck"})
		return true, ErrStuck
	}
	// After the results are in the history, so the guidance follows them
	// rather than splitting a tool call from its answer.
	a.adviseOnTriggers(ctx, emit)
	if check := a.wrapStopCheck(uses, results, wrapWasFired); check != "" {
		return true, a.stopForWrap(ctx, check, emit)
	}
	// Tools can cost money too (a subagent runs its own turns), and the
	// next model call is about to be made with a history this step just
	// grew. Ask again before paying for it.
	if spent, over := a.overBudget(); over {
		return true, a.stopForBudget(spent, nil, emit)
	}
	return false, nil
}

// CompactThreshold is the effective token count at which compaction runs,
// or 0 when disabled.
func (a *Agent) CompactThreshold() int {
	switch s := a.Settings(); {
	case s.CompactAt < 0:
		return 0
	case s.CompactAt > 0:
		return s.CompactAt
	case a.CompactPolicyFor(s.Model).Threshold > 0:
		return a.CompactPolicyFor(s.Model).Threshold
	case s.EffectiveWindow() > 0:
		t := s.EffectiveWindow() * 3 / 4
		if s.WindowOverride == 0 && t > MaxAutoCompactAt {
			t = MaxAutoCompactAt
		}
		if t < 8_000 {
			t = 8_000
		}
		return t
	}
	return DefaultCompactAt
}

// MaxAutoCompactAt caps the window-derived threshold: past it, long
// histories cost more and models attend worse, so compaction runs
// earlier than the model strictly requires unless compact_at says so.
const MaxAutoCompactAt = 200_000

// maxRejectedCalls bounds how often one turn recovers from the provider
// refusing a malformed tool call.
const maxRejectedCalls = 3

// rejectedCallNote is the harness text that tells the model its call was
// refused, with the provider's message trimmed.
func rejectedCallNote(err error, tools string) string {
	msg := strings.Join(strings.Fields(llm.ClassifyText(err)), " ")
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300]) + "..."
	}
	note := "[harness] Your last tool call was rejected by the provider before it ran: " + msg + ". Call the tool again with arguments that match its schema exactly."
	// gpt-oss reaches for tools from its training (search, open_file) that
	// this session does not have; naming the real ones ends the guessing.
	if strings.Contains(strings.ToLower(msg), "not in request.tools") && tools != "" {
		note += " The only tools available are: " + tools + "."
	}
	return note
}
