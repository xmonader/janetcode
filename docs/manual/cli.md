# Command-line reference

Part of the [janetcode manual](README.md); the [README](../../README.md) has the short version.

```
janetcode [flags] [prompt]        interactive session in the working directory
janetcode -p "prompt" [flags]     one prompt, headless, then exit
```

`janetcode --help` shows the dozen flags most people need; `janetcode
--help all` prints every flag, grouped, as the table below does.

| flag | what it does |
|---|---|
| `-p "<prompt>"` | run one prompt headless; assistant text on stdout, tool activity on stderr |
| `--output-format text\|json\|stream-json` | with `-p`: how the run reports itself (see below) |
| `--input-format text\|stream-json` | `stream-json`: a conversation on stdin, a turn per line (see [Streaming input](#streaming-input)); needs `--output-format stream-json`, and `-p` becomes optional |
| `--json-schema <json\|@file>` | with `-p`: answer with JSON matching this schema (see [Structured output](#structured-output)); exits 54 when no valid answer comes |
| `--max-wall-time <dur>` | with `-p`: stop the run once it has taken this long (`90s`, `10m`, `1h`), whatever it is doing, and exit 56. The result still says what was done; unlike a job runner's timeout, you get a result object instead of a killed process. With `--input-format stream-json` it bounds the whole session |
| `--no-wait-background` | with `-p`: do not wait for background jobs (`bash` with `background: true`) the session started once the last turn ends; they are killed on exit. By default the run waits for them, names them on stderr, and stops waiting at `--max-wall-time` or on Ctrl+C (both kill them) |
| `--max-tool-calls <n>` | with `-p`: stop before the tool call that would take the run past `n`, and exit 57. A batch of parallel calls that would cross the line is answered unrun as a whole; subagents' own calls are not counted |
| `--max-cost <usd>` | with `-p`: stop once the run has spent this much, and exit 55. Parent, children, and auxiliary model calls share one account. While a ceiling is active, model calls reserve the remaining budget one at a time, so overshoot is bounded by one call across the whole run. Tools still run in parallel. A model nothing can price is not held to the ceiling |
| `--max-turns <n>` | cap the model calls one turn may make; the eval runner's `--eval-max-turns` with the everyday spelling, so a benchmark can give a headless run and an eval run the same budget |
| `--eval-sandbox <profile>` | with `--eval`: run the eval agent's bash under a sandbox profile (`workspace`, `read-only`, `strict`); off by default. See [Sandboxing an eval run](evals.md#sandboxing-an-eval-run) |
| `--compact-at <tokens>` | compact the history at this size instead of the configured one; `--eval-compact-at` with the everyday spelling |
| `--model`, `--provider` | override the configured model or backend for this run |
| `--effort` | reasoning effort where the provider supports it |
| `--plain` | draw the terminal interface in ASCII (`+-|` borders, `>` and `*` marks) with a spinner that does not move, for the Linux console, a font without box drawing, or a quieter screen. `JANETCODE_PLAIN=1` does the same, and it is on by itself when `TERM=linux`; `NO_COLOR` turns colour off separately. For a screen reader, use `--screen-reader` (below) or `--web`, which has landmarks and live announcements |
| `--screen-reader` | a line interface for a screen reader or braille display instead of the full-screen one: every line is written once and never redrawn, with no animation, colour, box drawing or cursor movement, and every state is said in words (`Working.`, `Waiting for permission: bash go test ./....`, `Turn finished.`). Permission is answered by typing `y`, `a`, `r` or `n` (a reason may follow `n`); ctrl+c cancels a running turn and, at the prompt, exits. `/help`, `/cost`, `/retry`, `/voice` and `/quit` are its commands; everything else is sent to the model. On with `JANETCODE_SCREEN_READER=1`, `"screen_reader": true` in the config, or `ACCESSIBILITY_ENABLED=1` (which some desktops export when a screen reader starts); `JANETCODE_SCREEN_READER=0` keeps it off. See [The screen-reader interface](interface.md#the-screen-reader-interface) |
| `--theme <name>` | colour theme for this run: `auto`, `dark`, `light`, or a builtin or user theme name. Overrides the config for this run only; `--inspect themes` lists them |
| `--yolo` | run mutating tools without asking |
| `--auto` | auto mode: in-workspace file edits and known-safe reads run without asking; other commands still ask. `/auto` toggles it; shift+tab cycles ask → plan → auto → yolo |
| `--sandbox` | confine local bash with bubblewrap, docker or Landlock (sandbox-exec on macOS). File tools stay on the workspace host. Off by default; `/sandbox` toggles it |
| `--auto-edits` | auto-accept file edits; commands still ask. `/edits` toggles the same thing mid-session |
| `--readonly` | read, search and answer, but change nothing |
| `--dry-run` | the model plans and edits a preview; commands that change things are recorded, not run, and nothing reaches the disk until `/dryrun apply`. With `-p` the preview is printed at the end (stderr), and is the `dry_run` field of `--output-format json`. See [Dry run](interface.md#dry-run-see-the-whole-change-first) |
| `--append-system-prompt "<text>"` | add text (or `@file`) to the system prompt for this run (TUI sessions too); `JANETCODE_SYSTEM_MD=<file>` replaces the base prompt instead. Both are recorded in eval results, so a prompt A/B stays traceable |
| `--continue` (or `-c`), `--resume <id>` (or `-r`) | carry on the last session here, or a named one (including one started with `--bg`) |
| `--recover` | with `--resume` or `--continue`: carry on the turn the session died in (a crash, a kill, a lost machine) instead of sending a prompt; works with `--bg`. See [A turn the session died in](sessions.md#a-turn-the-session-died-in) |
| `--fork` | with `--resume` or `--continue`: carry on in a copy of the session, leaving the original as it was. The way on when another janetcode has that session open (see [One process per session](sessions.md#one-process-per-session)) |
| `--show <id>` | print a saved session's conversation as Markdown and exit. It takes no lease, so it reads a session another janetcode is running |
| `--audit <session>` | check a session's audit log against the session and print what the session did, turn by turn, from the record alone. The timeline includes prompts, model calls and costs, tool calls and permissions, file changes, and turn verdicts. Add `--deny <rules>` to preview which recorded calls match proposed deny rules. Both modes work offline. Exits 1 when the log and the session disagree (see [The audit log](sessions.md#the-audit-log)) |
| `--audit-replay <session>` | rebuild every model request of a recorded session from its log (system prompt, tool schemas, messages, each tool call with its authorization, result and file changes), compare each with the digest recorded when it was sent, and re-run the recorded replies through the agent loop with stubbed tools. No model, tool, network or provider is used. Exits 1 on any divergence (see [What the model saw, replayed offline](sessions.md#what-the-model-saw-replayed-offline)) |
| `--audit-export <session>` | write the session's portable audit bundle (JSON) to stdout, with API keys and configured secret values removed |
| `--search "<words>"` | search every saved session's conversation for all the words, any case, and exit: the matching sessions newest first, each with the turn and the line that matched |
| `--bg` | run the prompt in the background, print the session id, and return; reopen with `--resume`. What its permission mode asks about waits for `--answer`; it runs `--yolo` only when given (see [sessions](sessions.md)) |
| `--answer <id> [allow\|session\|deny\|<choice>]` | show, or settle, the permission request a `--bg` run is waiting on, or answer its open question: an option's number, its label, or your own words (`;` between several). A question the run already went on from takes a late answer. `JANETCODE_NOTIFY=<command>` runs a command each time one starts waiting |
| `--follow <id>` | watch a session another janetcode runs (a terminal, `--web`, `--acp`, a `--bg` run) as a read-only observer: it prints who holds the session and its events as they are appended, never takes the lease, and ends when the holder is gone. `--output-format stream-json` prints one [session protocol](protocol.md) object per line |
| `--add-dir <path>` | extra local directory file tools may read and edit this session (repeatable). The whole disk, your home directory or one above it, and janetcode's own directories are refused |
| `--file-mode <mode>` | `workspace` (default) or `explicit`: with explicit, the model may edit only what `--admit` and `/admit` name; reads are unchanged. A session remembers its mode and lists across `--resume`; the flag overrides them (see [file admission](interface.md#file-admission)) |
| `--admit <path>` | admit a file or directory for editing (repeatable); the headless way to answer the refusal's `/admit <path>` |
| `--attach <path>` | attach a file or directory as read-only context (repeatable); it cannot be edited until admitted |
| `--set <key>=<value>` | set a config key for this run only, repeatable: the keys `/config` takes, including the model slots (`route_cheap`, `strong_model`, `advisor_model`, `vision_model`), the features that use them (`escalate_after`, `advisor_mode`) and the decisions block (`decisions.enabled`, `decisions.model`, `decisions.endpoint`, `decisions.triage`, …). Nothing is written to the config file, and a key or value the file would be refused for is refused here |
| `--replay <session>` | re-run a saved session against the current code, with the model's replies read from the recording instead of bought: it reports the tool calls it makes now against the ones recorded, and needs no API key |
| `--what-if <session>` | counterfactual replay: see [What if: replaying a session with one thing changed](sessions.md#what-if-replaying-a-session-with-one-thing-changed) |
| `--from-turn <n>` | with `--what-if`: the first turn (1-based) to run live instead of from the recording |
| `--off <names>` | with `--what-if`: comma-separated behaviours to disable for the live part, the same names as `--eval-off` / `JANETCODE_OFF` |
| `--prompt "<text>"` | with `--what-if`: replacement text for `--from-turn`'s prompt, instead of the session's own recorded one |
| `--what-if-keep` | with `--what-if`: leave the worktree on disk instead of removing it, and print its path |
| `--json` | with `--what-if`: write the comparison report as JSON to stdout instead of text |
| `--sessions` | list the sessions recorded for this directory |
| `--worktree <branch>` | run the session in a git worktree on that branch (running a trusted `.janetcode/worktree.json` on first creation) |
| `--until "<cmd>"` | keep going until the command exits 0, at most five rounds |
| `--off-peak-by <deadline>` | wait for the model's off-peak hours that still finish by the deadline, then run `-p` or `--eval` (`--off-peak-estimate` says how long it takes). See [Off-peak scheduling](#off-peak-scheduling) |
| `--watch "<cmd>"` | stay running, re-run the command when files change, fix failures |
| `--watch-ai` | in the terminal session, act on `AI!` and `AI?` comments you save in the project's files (see [comments that call the agent](interface.md#comments-that-call-the-agent---watch-ai)) |
| `--acp` | speak the Agent Client Protocol on stdio, for an editor |
| `--mcp-serve` | serve janetcode as an MCP server on stdio: one tool, `janetcode_task`, runs a prompt in this directory and returns the answer, session id, verdict and usage. Read-only unless `--auto-edits`, `--auto` or `--yolo` is given; see [Extending](extending.md#janetcode-as-an-mcp-server) |
| `--web` | serve the session in a browser instead of the terminal |
| `--web-addr <host:port>` | listen address for `--web` (default `127.0.0.1:8787`). Loopback unless you name another host. The page requires the access token in the printed URL, on loopback too, since other users of the machine can reach it (`JANETCODE_WEB_TOKEN` fixes it) |
| `--inspect <subject>` | print one part of the session state and exit; `list` names them |
| `--inspect features` | print the whole feature catalogue: commands, keys, flags, tools, config keys. `--inspect "features <query>"` searches it and the embedded manual |
| `--doctor` | check config, credentials, providers, tools and report what is wrong. It ends with the repairs it could make itself, as `would fix: …` lines |
| `--doctor --fix` | carry out those repairs and print each change. Only the safe, obvious ones: a config key one or two letters from a real one, a missing config directory, an MCP login that has expired and has no refresh token, a directory of ours the owner can no longer read, a config file other users can read (made 0600). Credentials, which provider to use and the project's own files are reported and never changed. A `.janetcode/verify.json` that was never trusted is listed as `needs you:` with its commands and is not trusted for you: its commands are the repository's and run after every change, so read them and run `/verify trust` yourself. Running it twice changes nothing the second time |
| `--doctor mcp` | the extension report: every MCP server, hook and skill with its scope (user-global or project-local), source, transport, how it authenticates (no credential is printed), whether it is trusted and why, its capabilities and, for a server, its tools, prompts and resources. A server that is not running is probed with the handshake and the list requests only; no tool is called and no hook is run. `--output-format json` prints it as one JSON object. See "Staged trust" in the interface manual |
| `--doctor --output-format json` | the same checkup as one JSON object: `ok`, `failed`, each check with its `status` (`ok`, `fail`, `warn`, `info`) and `detail`, and the `repairs`. Exits non-zero when a check fails, like the text form |
| `--backup <file>` | write the config directory (config, permission rules, MCP trust and logins) and the data directory (sessions, memory, archives) to one tar.gz, mode 0600: it holds your API keys. Symlinks are left out |
| `--restore <file>` | put a `--backup` archive back. Files it holds are overwritten, files it lacks are left alone, and the files it replaces are first saved to `janetcode-before-restore-<time>.tar.gz` beside it, so `--restore` on that file undoes it. An archive with a path outside config/ and data/, or anything but plain files, is refused before anything is written |
| `--proof [commit]` | print the proof note attached to a commit (default `HEAD`): which session, turn and intent wrote each of its files, and what actually demonstrated the work; "no proof for `<sha>`" when none is attached, then exit |
| `--proof verify [commit]` | check the commit's signed evidence (see [Signed evidence](interface.md#signed-evidence-re-run-what-a-commit-claims)): the signature, that it is about this commit's tree, and every recorded check re-run in a throwaway checkout under its recorded sandbox profile, compared by exit code and normalised output. Claims with no record are listed as unverified assertions. Exits 1 when the evidence does not hold |
| `--proof key` | print this machine's evidence public key as a line for another machine's `<config>/evidence/trusted` |
| `--why-broke <test> [session]` | find the change in a session after which a test started failing, then exit. The test is a name (`TestParse` in a Go module, `tests/test_a.py::test_b` or a `-k` word in a Python project) or a quoted command; the session defaults to the newest one here. Each state is rebuilt in a throwaway directory from the session's recorded start snapshot plus its file changes up to that point, so the culprit can sit inside one squashed commit; the report names the change, its turn's prompt, the intent the model gave, its diff, the test's output there and, when a proof note says so, the commit it landed in. When the start plus every recorded change passes, the break came from a shell command or a hand edit and the search moves to the snapshots taken before each turn, ending at the work tree as it is now. No model call; the work tree, HEAD and index are never touched |
| `--recipe <name> [k=v ...]` | replay a saved recipe (`.janetcode/recipes/<name>.json`, see [Recipes](interface.md#recipes-replay-a-turn-for-free)) as tool calls, no model call and no tokens unless a step fails or, once every step has succeeded, the project's own [verify gate](interface.md#verification-gates) fails; `k=v` substitutes the recipe's parameters. Either failure hands over to the configured model the way `-p` running under `--until` does, or exits non-zero without one. MCP servers are started first only when a step calls one of their tools |
| `--init` | write a starter config file |
| `--init-project` | write a starter `JANETCODE.md` for this repository, from its languages, declared commands and layout, and exit. An existing one is never overwritten; `/init force` in a session replaces it. See [Project instructions](configuration.md#project-instructions) |
| `--allow`, `--deny` | add a permission rule for this run |
| `--safe-mode` | start with nothing from the project and none of your extensions: no hooks (yours or the project's), no MCP servers, no verify gates, no project permission rules, no project instructions (`JANETCODE.md`, `AGENTS.md`, `CLAUDE.md`), and skills, rules and agent profiles from your config directory only. `auto_approve` is off and `--yolo`, `--auto` and `--auto-edits` are refused. For a repository you have not vetted, or for telling whether a problem is janetcode's or something you added to it. It does not sandbox `bash`; add `--sandbox` for that |
| `--core-tools <list>`, `--exclude-tools <list>` | which tools the model is shown: only the `--core-tools` ones, none of the `--exclude-tools` ones. Comma-separated, globs allowed (`mcp__github__*`), MCP tools that connect later included. Unlike `--deny`, a filtered tool is not in the request at all, so it costs no tokens and the model never tries it. A plain name that is no tool of the session is an error (exit 42), so a typo cannot leave in place the tool it meant to remove |
| `--ask` | add a sensitive-call rule for this run: what it matches always asks, in every mode, e.g. `--ask '*(touches:**/.env)'` (see [Permission rules](interface.md#permission-rules)) |
| `--trust <level>` | the project's trust level for this run only, never written down: `untrusted`, `instructions` (its skills, agent profiles, custom commands and rules) or `full` (also its hooks, MCP servers, verify commands, allow rules and recipes). `JANETCODE_TRUST` does the same. See [Project trust](interface.md#project-trust) |
| `--mcp-auth <server>` | run the OAuth flow for an MCP server |
| `--list-models` | print the models the configured provider (or `--provider`) serves, with context window and output limit as the provider reports them, then exit. `--output-format json` prints an array of `{id, name, context_window, max_output}` |
| `--debug <file>` | append a timestamped timeline to `file`: each model call's start, duration, stop reason and usage, and every stream and tool event with its size (not its content). MCP messages are logged in full, so with MCP servers the file can hold what their tools returned. The same as `JANETCODE_DEBUG=<file>`; the flag wins when both are set |
| `--plugin "<args>"` | manage plugins from the shell and exit: the arguments `/plugin` takes, e.g. `--plugin list`, `--plugin "install https://github.com/someone/kit"`, `--plugin "trust kit"`. See [Plugins](extending.md#plugins) |
| `--update` | replace this binary with the latest release: the download is checked against the release's `SHA256SUMS` and written beside the old binary before it is renamed over it. A build from source says it is not a release; `JANETCODE_RELEASES` points at a mirror |
| `--uninstall` | remove this binary when janetcode installed it: install.sh leaves a receipt (`.janetcode.install`) beside the binary naming its checksum, and a release build is recognised by its version. A build from source that janetcode did not install is refused and left alone. Every path removed is printed; the config and data directories are kept and named |
| `--purge` | with `--uninstall`: also remove the config directory (settings, API keys, permission rules, MCP logins) and the data directory (sessions, memory, archives). `--backup <file>` first if in doubt |
| `--version` | print the version |

Eval flags (`--eval` and the rest) are documented under [Evals](evals.md).

## Output formats

A headless run is usually read by a program, and prose is a poor way to
tell one what a run cost or why it stopped. `--output-format` picks how
the run reports itself; it applies only to `-p` (and `--watch`).

- `text` (the default) is unchanged: the assistant's answer on stdout,
  tool activity, notices, the verdict and a usage line on stderr.
- `json` prints nothing on stdout until the end, then one object:

```json
{
  "type": "result",
  "harness": "janetcode",
  "result": "out.txt now holds the uppercased text.",
  "is_error": false,
  "exit_code": 0,
  "session_id": "20260911-153001-4f2a",
  "model": "claude-opus-5",
  "provider": "anthropic",
  "usage": {
    "input_tokens": 1840,
    "output_tokens": 622,
    "cache_read_tokens": 18304,
    "cache_write_tokens": 1792
  },
  "cost_usd": 0.0412,
  "cost_source": "reported",
  "num_turns": 6,
  "tool_calls": 9,
  "permission_denials": 0,
  "verdict": "tests pass",
  "duration_ms": 41230,
  "recoveries": {
    "prose_tool_calls": 1,
    "watchdog_kills": 0,
    "model_fallbacks": 1,
    "total": 2
  },
  "retries": 1
}
```

  `input_tokens` excludes cache reads, which are counted separately.
  `cost_source` is `reported` when the provider sent a figure with the
  response, `list price` when it was worked out from a rate table — an
  API-equivalent estimate, not money spent — and `unpriced` when neither
  is available. `verdict` is what the turn demonstrated, computed from
  what the harness watched rather than from what the model claimed.
  `evidence` is the session's verification evidence on the one status
  model: `status` (`passed`, `failed`, `not_run`, `cancelled`,
  `environmental`, `flaky` or `inconclusive`), `required` (code was
  edited), `blocks` (a success claim is not backed), `stale` (every check
  predates the last edit), `why`, and `checks[]` with each command's
  status, exit code, start and end time, output summary, files, `fresh`
  and any `advisory` from the decision service. It never changes the exit
  code, which stays authoritative. It is omitted when nothing was edited
  or checked.
  `recoveries` is the harness's repair work: `prose_tool_calls` were
  written as text and read back as calls, `watchdog_kills` are streams
  that stopped producing and were ended, `model_fallbacks` are calls that
  only succeeded on another model. A clean run reports zeroes. The field
  matters to a benchmark: a result reached after three rescues is not the
  same result as one reached without them, and a comparison blind to it
  credits the model with the harness's work. `/stats` says the same
  thing in the terminal. `retries` counts model calls that failed
  transiently — a rate limit, a server error — and succeeded on a later
  attempt; the backoff is already inside `duration_ms`, and this says how
  much of the wall time was the provider refusing rather than thinking.
  `served` is what the last model call's response said about who served
  it — its `model` field, a gateway's `provider` and `provider_model`,
  the response `id` prefix and the shape of its `tool_ids` — and
  `provenance_mismatches` counts the calls whose response named another
  vendor than the requested model's, with the first verdict in
  `provenance_mismatch` (both omitted when there were none). A gateway
  that answers one model name with another model leaves no other trace;
  see [Which model answered](evals.md#which-model-answered-and-runs-that-never-reached-it).

- `stream-json` prints one JSON object per line as things happen —
  `text` deltas, `thinking`, `tool_start`, `tool_result`, `notice`,
  `retry`, `discard`, `compacted`, `verdict`, `turn_done`, `background_job` — and ends with the same
  `result` object as its last line. Everything is newline-delimited, so it
  can be read a line at a time. A `retry` line carries `attempts`,
  `wait_ms` and the provider's reason in `text`; it is written when the
  call finally answers, since until then there is nothing to report.
  A `discard` line means the model call that streamed the `text` lines
  before it was cut off mid-stream: those deltas are void, and the retry
  streams its whole answer again after it. Text from before that call (up
  to the last `tool_result`) stands, and is in the `result`.
  A `background_job` line is written when a background job starts
  (`status` `running`) and when it ends (`finished`, `failed` for a
  non-zero exit, or `killed`), with `id`, `command`, `elapsed_secs` and,
  once ended, `exit_code`. The end lines of jobs still running at the last
  turn come before the `result` line, which stays the last line and is
  written once per turn as before.
  Every `tool_result` is preceded by a `tool_start` with the same `id`,
  including for a call that never ran — refused by a rule, hidden by
  `--readonly`, stopped by `--max-cost`, or naming a tool that does not
  exist — so a consumer can pair the two without special cases.
  `permission_denials` counts every refusal, whoever made it: a `--deny`
  rule, a hook, read-only mode, or the person at the terminal.

## Streaming input

`--input-format stream-json` keeps one process for a whole conversation.
A program writes one JSON object per line on stdin; each user message is
a turn in the same session, and each turn ends with its own `result`
line, so a driver knows when to send the next. The process exits at EOF
with the last turn's exit code. It needs `--output-format stream-json`;
a `-p` prompt, if given, runs first.

```text
{"type":"user","text":"read go.mod and say which Go version"}
{"type":"user","message":{"role":"user","content":[{"type":"text","text":"now bump it"}]}}
{"type":"control","subtype":"interrupt"}
{"type":"control_request","request_id":"r1","request":{"subtype":"interrupt"}}
```

The `message` and `control_request` shapes are Claude Code's, so a driver
written for it works unchanged. An interrupt cancels the running turn —
its result line has `is_error` true and exit code 130 — and the session
carries on with the next message; it is answered by a `control_response`
line carrying the `request_id`. One that arrives right behind a message,
before its turn has started, cancels that turn. Messages sent while a turn runs queue
behind it. A line that does not parse, or that carries a non-text block,
is reported as an `input_error` line and skipped. The counters in each
result (usage, cost, tool calls) are the session's so far, not the
turn's. Nothing can be asked on stdin, so a call the rules and approval
mode do not allow is denied: pick the mode with `--auto`, `--yolo` or
`--allow`.

## Structured output

`--json-schema` turns the answer into data. The schema is inline JSON or
`@path` to a file, and is checked before any model call. The model gets
one more tool, `structured_output`, whose input schema is yours; calling
it is how the answer is delivered. The harness validates each call
itself — many OpenAI-compatible servers ignore constrained decoding — and
a call that does not match goes back to the model with every violation
listed. A turn that ends without a valid call is nudged twice more, then
the run exits 54.

```sh
janetcode -p "how many Go files are under internal/?" \
  --json-schema '{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"]}' | jq .count
```

With `text` output, stdout holds the value alone and the model's prose
goes to stderr. With `json` and `stream-json` the value is the result
object's `structured_output` field. A schema whose top level is not an
object is accepted: the tool wraps it as `{"result": ...}` and the value
comes out unwrapped. Supported keywords: `type`, `properties`,
`required`, `additionalProperties`, `items`, `prefixItems`, `enum`,
`const`, the numeric and length bounds, `pattern`, `uniqueItems`,
`anyOf`/`oneOf`/`allOf`/`not`, and local `$ref` into `$defs` or
`definitions`. Unknown keywords are ignored; a remote `$ref` is refused.

## Off-peak scheduling

`--off-peak-by <deadline>` holds a `-p` run or an `--eval` until the
model's cheapest hours that still let it finish by the deadline, given
`--off-peak-estimate` (default 30m) for how long it takes; alone, it only
waits and exits 0, so it can go in front of any batch job:

```sh
janetcode --off-peak-by 18:00 --off-peak-estimate 4h --provider deepseek --model deepseek-v4-pro && ./run.py ...
```

The deadline is an RFC 3339 time, a local `HH:MM` (the next one) or a
duration (`8h`). The deadline always wins: a run that cannot fit a window
starts where the most of it falls inside one, or now. It prints one line
saying which, on stderr.

The built-in table holds DeepSeek's off-peak rate, half the peak price for
`deepseek-flash` and `deepseek-v4-pro` on `api.deepseek.com`. Peak is
01:00-04:00 and 06:00-10:00 UTC, Monday to Friday; every other hour,
weekends and Chinese public holidays are off-peak. It is the same
definition that [prices a call](configuration.md#time-of-day-rates), and
only 2026's holidays are known: a later one is waited through as if it were
a working day.

`offpeak.json` in the config directory, a JSON array of windows, replaces
the built-in table for this flag. It changes when a run waits, not what a
call is priced at:

```json
[{"provider": "x", "models": ["x-large"], "start": "16:30", "end": "00:30", "multiplier": 0.5}]
```

`start` and `end` are UTC and may cross midnight; instead of them, `peaks`
lists weekday peak ranges (`["01:00-04:00"]`), with `holidays` as
`YYYY-MM-DD` dates. `multiplier` is the fraction of the peak price paid,
`models` match by substring, `host` limits a window to calls sent to that
host, and `from` / `until` bound the dates.

## Exit codes

| code | meaning |
|---|---|
| 0 | the run finished |
| 1 | anything else, including a run whose output could not all be written to stdout (a full disk) |
| 41 | no API key, or the endpoint rejected it (HTTP 401/403) |
| 42 | the flags or the prompt do not make sense |
| 52 | the configuration file cannot be used |
| 53 | the turn hit its model-call cap |
| 54 | no answer matched `--json-schema` |
| 55 | the run reached `--max-cost`, or a persistent `spend.daily_usd` / `spend.monthly_usd` cap (see Spend caps in the configuration chapter) |
| 56 | the run reached `--max-wall-time` |
| 57 | the run reached `--max-tool-calls` |
| 58 | the run ended on a confirmed `CONFLICT:`: the task and a test contradict each other. Not an error: `is_error` is false and the result object's `conflict` holds the cited test, the task's words, the reason and what the harness checked |
| 59 | the model could not be reached: connection refused, DNS failure, a timeout before any reply, a dead stream, or 5xx/429 that outlasted the retries. The same test `eval` uses to count a run as INFRA. A rejected key is still 41, an interrupt 130, a wall-time stop 56 |
| 130 | interrupted, as a shell reports a SIGINT |

The code is also in the `exit_code` field of the result object, so a
caller reading only stdout still has it.

### Test integrity in a headless run

A headless run refuses its first write to each test file (`testguard`),
and when a turn that changed files is about to end it keeps a
test-integrity ledger (`testledger`): any test file the turn changed is
run again in its original form, in a throwaway copy of the tree, with the
turn's last passing test command (or the project's verify commands); and
the source lines the turn added are scanned for branches on a value only
a test holds (`if code == "SAVE-17"` where neither the task text nor the
file had `SAVE-17`). Either finding sends the turn back once, naming the
test or the line. The counts (tests modified and added, assertions
changed, whether the originals pass, the flagged lines) go on the session
log and into the commit's proof note. `JANETCODE_OFF=testledger` turns it
off.

The model may end a turn with
`CONFLICT: <test id> | <the task's words> | <why>` when a test
contradicts the task. The harness runs the tests once more: a claim
naming a test that exists and fails ends the run with exit 58; any other
is sent back once and then judged like any turn.
