# janetcode — project state

Checkpoint, not a journal: keep under ~100 lines. Per-round detail (commits,
tables, evidence) lives in `docs/notes/history.md`; experiment write-ups in
`docs/notes/*.md` and `docs/benchmarks/`.

## Current State
- Done: Go terminal coding agent (TUI, `--web`, headless `-p`, ACP). Anthropic
  (official SDK) + hand-rolled OpenAI-compatible providers, /connect presets,
  sessions/fork/rewind, compaction, permissions + verification gates, LSP, MCP
  (incl. OAuth), memory, skills, repo map, provenance/proof notes, evals,
  model slots + step routing with per-call evidence, optional Jev decision
  service (fail-open).
- Verified live: Dashscope `qwen3.7-plus`, OpenRouter `deepseek/deepseek-v4-flash`
  and others; the Anthropic path through the ai02 broker's Messages API
  (2026-09-30, docs/notes/anthropic-live.md), not api.anthropic.com itself.
- Windows: run under wine (tests + a live headless turn, docs/notes/
  windows-wine.md); PowerShell paths need a real Windows run (CI job).
- Last release: v0.4.0 (2026-12-26), repo public, built and published by
  release.yml from the tag. CI's Windows test job has failed since at least
  2026-12-23 (many packages); the Windows binary is compiled, not tested.
- Agent teams and spoken model names (2026-12-26): docs/manual/interface.md.
  Website: site/, written by `go run ./site/gen`, published by pages.yml.
- Rounds since 2026-09-24 (user expectations, qwengo parity 1-2, novel and
  wild ideas, t3code 2026-11-16): docs/notes/history.md and the CHANGELOG
  sections of the same names. Test broker: ai02
  (OPENAI_BASE_URL=https://api.ai02.ourhero.ai/v1). UI checks: `make
  ui-test ui-turn ui-a11y ui-visual` (UI_CDP_PORT/UI_VISUAL_CDP_PORT for
  concurrent runs). install.sh verified against the public v0.3.0 release.

- Hardening round (2026-12-22, branch hardening-2026-12, CHANGELOG
  Unreleased): five reviews of the whole tree, one commit per defect with a
  test that fails without it, then three independent reviews of the result.
  Needs Go 1.26.12; `make vuln` is a gate. Known limits: a missing cache-write rate still
  prices as $0; a login in one process during a token refresh in another can
  still be overwritten.
- Terminal and web interface round (2026-12-26, CHANGELOG Unreleased): 12
  features from a survey of other agents. Owed: Shift+Enter settings tried in
  real terminals, `caffeinate` on a Mac, a real plan limit resetting. Not
  built: PR checks in the UI, VS Code native diffs.
- Second round from the same survey (2026-12-26, CHANGELOG Unreleased). Owed:
  an A/B of `test_contrast` (`--eval-gate`), `max_tokens` refusals from live
  vLLM/TGI servers (fixtures are from memory), a real editor opening a web
  link.
- Third round (2026-12-26, CHANGELOG Unreleased): `sessions` tool, `/side`,
  `/pause`, web downloads, live web sessions, hooks on subagents. Owed: live
  sessions on macOS and Windows (compiled only) and behind a real
  `JANETCODE_WEB_URL` proxy; whether models use `sessions` when they should.
- Off-by-default features run on real cases (2026-12-23), with the numbers:
  docs/notes/feature-evaluation.md. `diff_fuzz` needs a working `bwrap`.
- Features from other coding agents (2026-12-24, CHANGELOG Unreleased): checked
  live on Z.ai (rename, AI! comment, quota, hook-skip prompt, undo).
  Owed: DeepSeek's effort fields and off-peak price against a funded
  account; whether an effort tier changes how much GLM 5.4 and Kimi think;
  `cold_prune`'s effect on answers (off; one case in 212 sessions).
- Ideas from Maki (2026-12-24, CHANGELOG Unreleased): partial output on
  cancel, subfolder instruction files, subagents continued after a restart
  (`/recover` too); all three tried live. `outline_reads` stays off, no gain
  measured (docs/notes/feature-evaluation.md).
- `make ui-test` dies at interact.mjs:1091 ("Failed to fetch" on the lease
  release) with chromium 2026-12, before it prints its results; with that
  line tolerated every check passes.

## Next
- crush/freebuff round (2026-12-18, CHANGELOG Unreleased): numbered secret
  placeholders written back by file tools (incl. script calls); switches
  `workingset`, `pruneerrors`, `sigrecover`, `reindent` (edit_file +
  apply_patch) on; config `compaction_policies`, `turn_note_models`,
  `batch_note_models`, `session_affinity_header`, `cache_warming`,
  `cache_ttl` off by default; admit section no longer moves the cached
  prefix. Owed: effbench A/B of the four switches and two notes
  (deepseek-flash + Kimi, 3 seeds), affinity header against ai02 cache
  misses, reindent on gpt-oss-20b, Anthropic live check of warmer /
  sigrecover / 1h TTL. Run outputs are not on this machine.
- `context_meter`/`context_edit` stay off by default until 6+ runs on
  `large` plus glm-5.3; `call_result` token savings need an A/B run
  (both in docs/notes/history.md, moved 2026-12-22).
- Live-verify against api.anthropic.com itself (needs an sk-ant key).
- Make the Windows test job pass.
- All GitHub issues #1-#12 closed (2026-11-16); #1-#3, #5, #8-#12 landed on
  master after v0.3.0 (CHANGELOG "Unreleased"), each closed with its commits.
  For a release: `make release-gates` + `make repro-check`, then push the tag.
- t3code round, live checks left: phone approval end to end over tailscale serve (machine needs
  `doas tailscale up`, Tailscale 1.104.7 installed); a real `op read`; the
  ntfy hook against a real topic.

## Known Gaps (verify before relying on)
- Issue #11 (unreleased): docs/manual/protocol.md. Web control lease +
  observers (internal/sessionproto, webui/control.go), `--follow`, ACP
  ordering/conflict, subagents retired on a session switch. The TUI is
  deliberately not a lease client (flock process lease only; protocol.md).
- Eval Wilson CI pools repeated runs as iid.
- Mid-turn Jev consumer rejected twice on measurements (docs/notes/jev.md);
  revisit only with a harness-side "did the state change" check.
- app.js keeps the transcript render, event stream and header chips: find
  and markdown export read the DOM caches render() writes, so splitting
  further needs a render/stream interface.
- Left open from the deep review: seatbelt mach-lookup allowlist is
  untested on a Mac; the `workspace` sandbox keeps unix sockets (use
  `strict`).
- `/pr` and `/pr-comments` verified live against github.com 2026-11-16
  (docs/notes/github-live.md). The Action on a hosted runner is not: the
  account's Actions jobs do not start (billing) and the repo has no secret.
- t3code round gaps: secrets are memory-only (lost on resume); ssh remote
  secrets sit in a private file on the remote (0600, in memory where it has
  /dev/shm) between two ssh calls, a minute at most; codex delegate cost is unknown
  (tokens only); op:// values cached 5 min; --bg runs get no deep link.
- Landlock egress is by port (a remote host on the proxy's port is reachable);
  only used when bwrap (netns + unix-socket bridge) and docker (isolated net +
  sidecar) are both unavailable. Docker sidecar needs busybox nc in the image.

## Key Decisions
- ctrl+r is reverse prompt search (shell convention); effort cycling moved to
  alt+e. Every prompt key goes through internal/keymap (2026-09-30).
- A project's skills/agents/commands/rules/recipes need project trust
  (`instructions`); hooks/MCP/verify/allow rules/recipes need `full`.
  JANETCODE.md/AGENTS.md/CLAUDE.md are always read (2026-09-30).
- `verify_baseline` is on by default, orient advice off (2026-10-02,
  docs/benchmarks/orient-baseline). Small repos are inlined in turn 1
  (2026-10-08, docs/benchmarks/lean-ab). Live evals: use the broker's
  self-hosted routes and compare on one `served.provider`.
- A compiled agent loop (`run_plan`, explore-then-compile) was measured and
  rejected 2026-10-02 (docs/benchmarks/jit): models barely use it and it
  saves nothing; the code stays on branch development_jit. Before any live
  eval, check the serving provider: the ai02 broker silently served Kimi
  for every model name on 2026-10-01.
- The Go SDK drives the binary over ACP rather than importing the builder
  (2026-09-30).
- Go + bubbletea; product name is janetcode, not the Janet language (2026-09-07).
- Anthropic via official SDK; OpenAI-compatible hand-rolled to tolerate dialects
  (Qwen, DeepSeek, vLLM, Ollama, OpenRouter) and learn quirks from 400s (2026-09-07).
- History is append-only (preserved thinking rejects edited history); compaction
  starts a fresh history keeping a verbatim tail (≤6 msgs, ≤12k tokens).
  `Agent.Prune` rewrites only old tool_result text, never thinking blocks (2026-09-08).
- A turn's tool results go back in one user message; history stays
  provider-valid on every return path, including cancellation (2026-09-07).
- Sessions rotate to a new file when history shrinks; pre-compaction
  transcripts are never overwritten (2026-09-07).
- Credentials are redacted once at `Agent.runSafely`, the point every tool
  result passes, not per sink (2026-09-22; `Off["scrub"]` disables).
- Credential env vars matched by whole `_`-separated words anywhere in the name;
  `GITHUB_TOKEN`, `NPM_TOKEN`, `CARGO_REGISTRY_TOKEN`, `AWS_ACCESS_KEY_ID` kept
  because their CLIs need them (2026-09-22).
- Auto-approve never skips the command guard (2026-09-22).
- Usage errors are `headless.BadInput` (exit 42) with one plain line; a
  message never names a TUI command from the CLI (2026-09-25).
- A missing path on read_file/list_dir is an answer, decided once in
  `present.EndOf` for TUI, web and replayed sessions (2026-09-25).
- Malformed tool arguments are mended or wrapped (`llm.InvalidArguments`)
  in the provider and refused per call in the agent, never a stream error;
  the Anthropic path is untouched (2026-09-25).
- `--web` off loopback is token-gated; loopback stays origin/Host-gated only.
  `--bg` status and approvals are sidecars beside the session file
  (`.bg.json`, `.bg-answer.json`), polled, no daemon (2026-09-25).
- New flags land in `--help` "Advanced" unless filed in `helpGroups`
  (cmd/janetcode/flags.go); new slash commands must be filed in the TUI
  `helpGroups` (a test enforces it) (2026-09-24).

## Architecture Notes
- `internal/llm` is the provider-neutral core: Message/Block, ToolDef, Request,
  Event, `Provider.Stream(ctx, req, emit)` → Response.
- `internal/agent.Agent.Run` is the loop; `Approver` is the permission hook.
- TUI never touches agent state mid-turn: the agent goroutine pushes events into
  `eventQueue` (drained on `flushMsg`) and sends `agentDoneMsg`/`permissionMsg`/
  `askMsg` through `model.send`.
- Terminal background is detected once before start; creating glamour renderers
  with AutoStyle later re-queries the terminal and eats keystrokes.
- Markdown renders per blank-line block with a per-entry cache (glamour ≈0.9 s per
  20 KB); guard: `TestStreamingLargeAnswerStaysResponsive`.
- Exit codes live in one table, `internal/headless` `exitRules` (41 = auth).
- Testing the TUI under a real pty: answer OSC 11 and DSR queries or
  bubbletea/termenv blocks for 5 s.
