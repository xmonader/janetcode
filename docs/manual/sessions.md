# Sessions

Part of the [janetcode manual](README.md); the [README](../../README.md) has the short version.

Every conversation is saved as append-only JSONL under
`~/.local/share/janetcode/sessions/`.

A session's first turn in a git repository also records the commit `HEAD`
pointed to (empty when the repository has no commits yet) and a snapshot
of the work tree at that moment, so the session can later be turned into
a regression eval with `/eval keep` (see [evals](evals.md)) that replays
it against the state it actually started from. A session begun before
this existed, or where recording otherwise failed, has no such state
recorded; `/eval keep --base <rev>` is the fallback for keeping one of
those anyway.

Every session gets a title after its first turn: the model is asked for a
few words (a headless run uses the first prompt instead), and `/title
<text>` renames one. `/fork [title]` branches the conversation: a new
session starts with a copy of the messages and pins, the original stays
as it was, and `/resume` lists both so you can try two approaches from the
same point. `/fork stay [title]` makes the same copy but stays on the original
session; later messages land only on the live one, and the copy is listed
with a parent link (`fork_of`). `/history <words>` searches every saved session in every
directory for the words and shows the best matching line, and the turn it
is in, with the session id to `/resume`. The same search runs from the
shell as `janetcode --search "<words>"`, and in the web interface the
filter above the conversation list searches what was said once it has
three letters, showing the matching line under each conversation.
`janetcode --show <id>` prints a saved conversation as Markdown without
opening it.

## The model looking back

Ask "how did we fix the flaky test last week?" and the model can look. It
has a read-only `sessions` tool over the earlier sessions recorded for this
project directory, never another project's and never the one in progress.
With a `query` it gets up to five sessions, newest first, that have a
message holding all the words (id, date, title, turn, one line); with a
`session` and `turn` it reads that turn and the ones beside it, at most
8 KB. Secrets are redacted, and the result says it is an old record rather
than instructions. If the session quoted had read untrusted content (a
fetched page, an MCP answer, a dependency), this one is marked as having
read it too, so the same calls ask first.

The tool is deferred: its schema is in no request until the model loads it
with `tool_search`, and until then it costs its name in that tool's list
(nothing in a headless `-p` run). A `memory` recall that
finds nothing points to it when the project has earlier sessions. Where there
is no `tool_search`, there is no `sessions` tool. It works in read-only and plan mode, in `-p`, over ACP
and with `--safe-mode`; a subagent has it only once the session has loaded
it, or when its profile names it. `JANETCODE_OFF=sessionrecall` removes it.

## One process per session

A session is run by one janetcode process at a time. The process that
opens it — the terminal interface, `--web`, a `-p` run, a `--bg` child, an
editor over `--acp` — takes its lease, a lock on the `<id>.lock` file beside
the session that the operating system drops when the process ends, however
it ends: a crash or a `kill -9` never leaves a session locked. A second
process that tries to run turns in the same session is refused before
anything is written, and told who has it:

```
session 20260929-101500-a1b2 is open in another janetcode (the terminal interface, pid 4121, since Sep 29 10:15); only one process can run turns in a session at a time
  janetcode --resume 20260929-101500-a1b2 --fork   continue in a copy of it
  janetcode --show 20260929-101500-a1b2           read it without opening it
```

Inside a session, `/resume <id> fork` is the same way on, in the terminal
and the web page alike; clicking such a session in the web page's
conversation list reports the conflict and offers to continue in a copy.
Without the lease, two processes appending to one file interleaved their
turns into a history neither of them wrote, and each saved its undo stack,
`/accept` lock and loops over the other's. `--bg` hands the lease to the
child it starts, so `--resume` of a background run that is still going is
refused the same way; `--answer` and `--sessions` read its sidecars and need
no lease. Within one process the lease is shared, so nothing refuses a
session the same process already has open.

To watch a session another process runs without taking it, use
`janetcode --follow <id>`: a read-only observer that prints the session's
events as the owner appends them and ends when the owner is gone. Several
browser pages on one `--web` server are told apart too: one controls, the
others observe or are refused with a conflict that carries the current
state. [The session protocol](protocol.md) specifies both.

`janetcode --bg "prompt"` starts that prompt in a detached child, prints
the session id, and returns. Reopen it with `--resume <id>`. Armed `/loop`
jobs are stored on the session and restored when that session is resumed.

The child runs in the permission mode you give it (the default, or
`--auto-edits`, `--auto`, `--readonly`, plus any `--allow`, `--deny`, `--core-tools` and `--exclude-tools`
rules). A call that mode asks about waits until you answer it; nothing
runs unasked unless you add `--yolo`:

```sh
janetcode --bg --auto-edits "fix the tests"   # edits run, commands wait
janetcode --sessions                          # [background: waiting for an answer: bash go test ./...]
janetcode --answer <id>                       # shows the request and its preview
janetcode --answer <id> allow                 # or session (this tool for the rest of the run), or deny
```

`--sessions` shows every background run's state (running, waiting, done
with the first line of its answer, or failed with the error), so it is
also the "what happened while I was away" view. Set `JANETCODE_NOTIFY` to
a command and it runs each time a run starts waiting, with
`JANETCODE_SESSION`, `JANETCODE_ASK` and `JANETCODE_ANSWER` (the command
that allows it) in its environment and the provider keys removed, so the
request can reach your phone:

```sh
export JANETCODE_NOTIFY='curl -s -d "$JANETCODE_ASK — $JANETCODE_ANSWER" ntfy.sh/my-private-topic'
```

The child's own log is the `.bg.log` beside its session file.

### When the model asks a question

A question from the model (the `ask` tool) waits in the same sidecar.
The model is asked to give each question a recommended option, and a
background run waits for an answer only `ask_timeout_unattended` (default
2m), then goes on with the recommendation and says in its reply which
choice it assumed. The question stays open after that: answer it late and
the model gets the answer before its next step, with a note that it went
on without it, so it can change course.

```sh
janetcode --answer <id>                       # Which port?  1. 8080  2. 9000 (recommended)
janetcode --answer <id> 1                     # an option's number, its label, or your own words
janetcode --answer <id> "8080; alpha"         # several questions: one answer each, separated by ;
```

A question without a recommendation is never answered for you. In a
background run it does not hold the run either: the question is recorded,
the model is told so and carries on with work that does not depend on it,
and your answer (`--answer`, or the dashboard's reply) reaches it as a
message. The run keeps at most one such `pending_question` in its status
(the same question again reuses it, a different one replaces it, an answer
clears it), a permission request it cannot get is recorded the same way,
and a run that ends with one still open is listed as "finished with a
question waiting". The web dashboard shows those runs first, under
**Needs you**.

A background run that died and is picked up again with `--bg --resume <id>`
(no prompt, that is `--recover`) is refused, with a status saying why, if
the permission mode or the project trust level is wider than the run
started under; reopen the session with `--resume` to continue it under the
current settings. A subagent attempt left open by a restart is never rerun,
and the notice says when it started under a narrower mode.

The same waiting applies everywhere a turn may have nobody watching it:
a goal round or a `/loop` firing in the terminal or the browser waits
`ask_timeout_unattended`, and a turn you typed waits `ask_timeout`
(default: as long as it takes). The terminal and the page show the
recommendation, preselected, and the countdown; once the turn has gone
on, the question stays up and an answer still reaches the model (esc, or
Dismiss, closes it). A headless `-p` run, an editor over ACP and the SDK
have nobody to ask: a question with a recommendation goes on with it at
once, and one without is refused, as before.

```sh
janetcode --sessions        # list sessions for this directory
janetcode --continue        # resume the newest one
janetcode --resume <id>
janetcode --bg "fix the tests"
```

Inside the TUI, `/resume` lists the sessions for the directory and
`/resume 2` reopens one.

## A turn stopped by a plan limit

When a turn ends because a plan's usage window (5-hour, weekly and the
like) is used up, and the provider says when it resets, the terminal
and the `--web` page wait for that time and then carry the turn on by
itself. The turn still ends with its error; under it a note names the
limit, the reset in local time (of the machine janetcode runs on) and how
to call the wait off, and the status line counts down. At the reset, plus a few seconds chosen at random, the refused
request is sent again as it was: no new message from you, and calls that
already answered are not run again. The permission mode is the one in
force at that moment; continuing approves nothing.

The reset time comes from the refusal (`Retry-After`, a reset field, or
"resets in 3 hours"), or else from the provider's quota where `/usage`
can ask it. With no known time, an empty balance or a rejected key, the
error is all you get. A reset more than 24 hours away is only shown.
With several keys, rotation is tried first.

Esc (in the page: in the message box), a new prompt, `/recover`, changing model or provider, `/clear`,
switching session and quitting all call the wait off. If the limit is hit
again after continuing, it waits again only for a later reset, and at
most 3 times. `"limit_resume": false` (`/config limit_resume false`)
turns this off. Headless `-p`, ACP and the SDK fail as before.

## A turn that failed or was cancelled: /retry

After a turn that ended on a provider error, or that you cancelled,
`/retry` (in the terminal, the browser and the screen-reader session)
runs it again without retyping. It carries the turn on from where it
stopped: the model is sent the conversation as it stands, so your prompt
is not there twice and a tool call that already answered is not run
again. The error in the terminal names the command when it applies.

It works only while idle, and it says why when it cannot: nothing failed;
the model's reply had already arrived when the turn stopped; or the
conversation has changed since (an `/undo`, or something added to a
cancelled prompt, which the model is then told to leave alone). In those
cases send a message. The retried turn is a turn of its own for `/undo`:
it reverts what the retry changed, and a second `/undo` what the failed
attempt changed.

The **Retry** button on an error card in the browser runs `/retry`, and is
there after a reload too. Where `/retry` cannot apply, it sends the last
prompt that page sent, if it has one.

## A turn the session died in

A janetcode that is killed, crashes or loses its machine in the middle
of a turn leaves that turn open on the log. Reopening the session says
so — `turn 4 was interrupted during its tool calls (2 finished, 1
running, 0 not started); /recover carries it on` — and `/recover` (in
the terminal and the browser) or `--recover` (with `-c` or `--resume`,
headless or `--bg`) carries it on as the next turn, with no new message
from you. What the model gets for the step it was in:

- a call that **finished** keeps its real result (also when you resume
  without recovering: the result is on the log even though the step's
  answers never reached the history);
- a **read** that was running runs again;
- a **change** that was running (an edit, a write, a command) is never
  run again: the model is told it may or may not have happened, with
  the evidence — whether the file now holds what the write would have
  written, whether the edit's new text is there and its old text gone,
  or the repository's short status for anything else;
- a call that **never started** (it was waiting for your approval) most
  likely did not run, and the model is told to check before issuing it
  again.

A model call that was streaming is simply made again. A turn you
stopped yourself, or one that ended on an error, is not "interrupted":
every way out of a turn but a crash records its end. Sessions written
before this existed are never offered a recovery. What is not covered,
and why, is in `docs/notes/durable-turns.md`.

## The audit log

Every event a session records — each model call with the model, provider,
route, usage and cost it was made with; each tool call and its result;
what authorized each call that could change something (a permission
rule, the mode, a hook, or your answer at the prompt) and what refused one;
and every file a tool changed, with the sha256 of its content before and
after — also gets a record in `<id>.audit` beside the session. Each record
carries the hash of the one before it, so the chain cannot be edited in the
middle without every record after it changing.

```
janetcode --audit <session>
```

checks that chain against the session and prints what the session did,
from the record alone, without running a model, a tool or anything on the
network. At the bottom it says whether the two agree:

```
turn 1
  user       delete the build directory
  model      deepseek-v4.1-flash [openai, in 1840 out 96, $0.0004]: I will remove it.
  permission bash allowed by the user: allow
  call       bash {"command":"rm -rf build"}
  result     bash ok: (no output)

audit: intact — 5 events vouched for by 6 chained records
head 3f0c…  (keep it to show later that nothing was cut off the end)
```

Preview a deny rule against the tool calls in an intact audit log before
adding it to your permissions.

```sh
janetcode --audit <session> --deny 'bash(git push *)'
```

The preview lists the matching turn, event, and rule. It uses the saved
arguments and the session's starting directory. For host rules, use tools
whose destination is in the arguments, such as `fetch_url`. Use `--what-if`
to see how a model responds to a restriction.

An event changed after it was written, one removed from the session, one
added to it by anything but janetcode, and a record edited in the audit log
are each named, and the command exits 1. Both files are in janetcode's data
directory, which the file tools and the command guard already treat as
janetcode's own: the model has to ask before it can touch either. What a
chain cannot show on its own is the end of both files cut off together;
the head hash `--audit` prints is the thing to keep somewhere else if that
matters. A session recorded before the audit log existed gets one from its
next event on, and the report says how many earlier events nothing vouches
for. `--replay` prints the same verdict before it replays a recording.

### What the model saw, replayed offline

The audit rule is that whatever the model was shown is in the record. Each
model call also writes a `model/request` event: the model, provider and
reasoning tier, and the sha256 of the system prompt (with its memory, skill
index, pins and modes), of the tool schemas and of the messages, written
before the call is made. The system prompt and the tools are stored in full
the first time and again only when they change. Tool results are recorded
as the model received them, after secrets were removed from them.

```
janetcode --audit-replay <session>
```

rebuilds every request from the log alone and compares each rebuild with
the digests written when it was sent. It joins each tool call to its
authorization, its result (and the text the model was next shown for it)
and the files it changed, and counts the verification gates. It then feeds
the recorded replies back through the agent loop with read-only tools on an
empty directory and every other tool stubbed (the same machinery as
`--replay`) and checks that it makes the same tool calls with the same
arguments. No model is called, no tool runs, no connection is opened, the
workspace is not touched, and no provider or key is needed. It exits 1 when
anything diverges: a message the model saw that no event accounts for, an
edited system prompt or tool schema, a call whose logged arguments differ
from what the model sent, a call with no result, a result the model was
never shown, or a broken audit chain. A session recorded before requests
were logged says so instead of passing.

```
janetcode --audit-export <session> > bundle.json
```

writes a portable bundle: the session record, the audit chain's head and
verdict, the replay verdict and the events. Every string in it is passed
through the secret scrubber, and the values of the configured providers' API
keys, of every environment variable named like a credential and of secrets
you typed at a prompt are removed wherever they occur. The bundle records
how many spans were replaced; because the chain and request digests were
computed over the unredacted record, the verdicts in the bundle are the ones
taken at export time.

A run with no one to ask — `-p` whose stdin is not a terminal — refuses
what its mode leaves to ask by itself, and the record says so:
`REFUSED by headless: no one to ask (deny)`, not "the user".

A shell command names no paths, so for bash the work tree is read around
the call: `git status` before and after, and the sha256 of every file
either lists. Each file the command created, changed or deleted gets a
`changed` record against the call, as a file tool's does. The limits: only
in a git repository (a directory outside git has no index to compare
with); ignored files are not seen; a background job still writing after
its call returned is credited to the next bash call; and a work tree with
more than 500 changed files, or a status slower than five seconds, is
skipped rather than hashed.

## Rewinding a session

`/undo turn n` (see
[the interface manual](interface.md#going-back-to-before-a-turn-undo-turn-n))
puts the work tree back to before turn n and rewinds the conversation
with it. The session file is where that happens, and the rule the file
lives by does not bend for it: the log is append-only, so nothing is cut
out. The dropped turns' events stay on disk exactly as they were
written. What is appended is one more record — a replacement event that
shadows the surface events of those turns and stands in their place,
carrying the note the model sees.

That is the same mechanism compaction uses: a summary event replaces the
messages it summarises rather than deleting them. Resuming a session
folds the log into the model-visible conversation by following those
replacements, so a `--resume` after a rewind sees the rewound
conversation and not the dropped turns — and the live session sees it
for the same reason, because the rewind re-folds the log rather than
editing the messages in memory by hand. `janetcode --resume <id> --inspect events` still
shows every event, dropped turns included: the file remains the full
record of what happened, including the fact that it was rewound.

Turn numbers are not reused. The log keeps the dropped turns, so the
next turn carries on after the highest number the session has ever
written rather than starting again at n — two different turns keyed the
same number is exactly what a resume refuses to produce.

A compaction between turn n and now is the one case a rewind declines:
the summary replaced the messages that marked where turn n began, so
that point can no longer be located in the conversation. The files go
back anyway and the preview says why the conversation did not.

## Scheduled loops and their journal

`/loop` and the model's `cron` tool (`add`, `list`, `cancel`, `history`) arm
prompts that fire on an interval; the armed set is saved on the session and
restored on resume. Next to the session file, `<session>.cron.log` is an
append-only journal of what happened to each job: `added`, `fired`,
`catchup`, `stale`, `skipped`, `done`, `cancelled`, `observed`, `mandate-changed`, `approved`. It is capped (the newest
200 lines survive compaction), a damaged line is skipped, and the session
record itself is unchanged, so older sessions load as before.

Catch-up after downtime: on resume each job's last run is read from the
journal. Occurrences that fell due while janetcode was not running are
**coalesced into one catch-up firing** a couple of seconds after restore,
never a burst, and the journal records how many were missed. If the gap is
over 24 hours the missed occurrences are dropped (`stale`) and the job
resumes its normal schedule. A job with no journal history starts a fresh
baseline and does not catch up. `cron history` (optionally with `id`) shows
the recent entries.

**Observe mode.** `/loop --observe 5m <prompt>` (or `mode: "observe"` in the
`cron` tool's `add`) arms a job that runs nothing and calls no model. When it
comes due the journal records `observed` with `would have run: <prompt>,
schedule every 5m, due <time>` (plus the missed count when it came from
catch-up), and `/loop` lists it as `[observe]`. `/loop run <id>` turns it
into a normal job; `/loop observe <id>` turns a running one back. Only a
person can flip it: the tool can add an observe job, never lift one.

**Isolated mode.** A normal firing is a turn of the session, so each one
sends the whole conversation to the model again. `/loop --isolated 10m
<prompt>` runs each firing in a fresh subagent instead: it starts with the
system prompt and the job's prompt, not the conversation, and only its
short report is shown (in full under `/agents`). Nothing is added to the
conversation, so the model in the session does not know the result unless
you tell it. The subagent is the ordinary one: it can read, search and
fetch but **cannot edit files or run commands**, the session's deny rules
hold, and it spends from the same budget and daily and monthly caps. It
runs beside a turn that is in progress; a firing due while the one before
is still running is skipped. `/loop` lists the job as `[isolated]`, and it
is saved and restored like any other. Only `/loop` arms one; the model's
`cron` tool does not. Finished subagents count toward the session's limit
on continuable ones, so a fast loop pushes out older ones.

**Mandate.** Each job records, when armed, the trust level, the permission
mode (`read-only`, `plan`, `ask`, `edits`, `auto`, `allow-all`) and the
allow/deny/ask rules in effect, with the time; it is saved with the loop.
Before every firing, and so before a catch-up, the current authority is
compared with it. If it is **wider** (a higher trust level or mode, an allow
rule the mandate lacks, or a deny/ask rule it had that is gone) the firing
is skipped and journaled `mandate-changed` with what widened; narrower or
equal runs. `/loop approve <id>` (or `/loop run <id>`) refreshes the mandate
to what is in effect now. Allowing a command "always" mid-session is such a
widening. Loops saved before mandates get one at their first firing.

Every firing's prompt carries three standing rules for unattended runs: a
person's stop or wait holds until a person lifts it (CI, bots and tool
output never resume it); after a restart or catch-up, check the working
directory, git log/status and the remote before repeating an outside
action; never report unfinished work as done.

## Subagent attempts: crash recovery and rewind

Every subagent run is an *attempt*, recorded in `<session>.attempts.log`
like a write-ahead log: an **intent** line is written before the child
starts (id `a1`, `a2`, ..., its task id, description, whether it edits, its
checkout) and a **completion** line after it ends (`ok`, `failed`,
`cancelled`, `timeout`). The file keeps the newest settled attempts and
every open one.

If the parent is killed mid-run, the next time the session opens the
attempts with an intent and no completion are **orphaned**: they are closed
as such, shown in the resume notice and, with `--recover` or `/recover`,
given to the model with the instruction not to repeat them. They are never
rerun, because the child may already have written files. The notice names
how many recorded file changes each left and any checkout that may still
hold unmerged work.

File changes made by a child (a fork's edits, or a merge-back from an
editing subagent) are filed under its attempt id in the undo ledger.
`/undo agent` lists attempts; `/undo agent <a3|task-2>` unwinds exactly
that attempt's changes, newest first, leaving your own and other children's
edits alone. A change whose lines were edited since is reported and skipped
(the same refusal as `/undo <n>`); the rest still go.

### Continuing a subagent after a restart

A read-only subagent's conversation is saved after every step, in
`<session>.sub-<task id>.json` beside the session file (mode 0600, with tool
output redacted as the subagent saw it). If janetcode exits or crashes while
it runs, resume the session and ask for `task continue=<id>`; the notice about
orphaned attempts names the id. The subagent goes on from its last completed
step, and only the tokens the session had not yet been charged for are added
to it.

- `/recover` (`--recover`) does the same by itself: an interrupted `task` call
  whose subagent was saved is continued, not run again from the start. Without a
  saved copy it is run again.
- Only unfinished subagents are kept: cut off, failed, cancelled, timed out or
  stopped at a limit. A subagent that reported normally has no file.
- It is rebuilt as a new read-only subagent would be, under the current
  permission rules and tools. A tool that is gone is left out; if its model is
  no longer available it runs on the session's, and says so. If the agent or
  persona it ran as is gone, it cannot be continued.
- Editing subagents and forks are not saved and cannot be continued.
- A session keeps at most 16 saved subagents of at most 8 MiB each. They are
  deleted with the session, and a `/fork` of the session does not get them.

## Fork lineage in the listing

Because `/fork` records which session a copy came from, every listing of
sessions — the `/resume` picker, `janetcode --sessions`, the web UI's
session list — draws the branches instead of a flat run of rows:

```
20250915-101500-ab12  the parser rewrite
└ 20250915-112000-cd34  the lexer branch
  └ 20250915-131000-ef56  the lexer branch, without the cache
20250915-090000-7788  a stray fork   (fork of 20250901-120000-9900, not listed here)
```

The rules are the same everywhere:

- Sessions that are nobody's fork keep the order the listing already
  used — most recent activity first, settled ones last. A fork follows
  the session it came from, and forks of one session keep that same
  order among themselves.
- The session you are in is marked `current`, a settled one `settled`.
- Indenting stops after three levels: a longer chain is still listed, at
  that depth, with a `…` instead of the branch mark.
- A fork whose parent is not in this listing — deleted, or made in
  another directory — is listed at top level and says where its parent
  went, rather than looking like a conversation that started on its own.
- Typing in the `/resume` picker filters the list and keeps a match's
  parents on screen, marked `parent of a match`, so a fork is never shown
  adrift from the conversation it branched off.

When the context grows past `compact_at` tokens (80k by default: far below
any modern window, because a smaller working context is cheaper, caches
better and is attended to better), or the model reports the prompt is too
long, the history is summarised into a handoff note and the conversation
continues in a new session file. A "too long" error that names the model's
real limit lowers the threshold for the rest of the session. `/compact`
does this on demand.

Text after the command says what that one summary must keep in detail:
`/compact keep the migration order and the failing test names`. It goes at
the end of the summary request only, so the provider's prompt cache is used
as before, and it is not recorded as a message of yours. With it a summary is
always written: neither pruning alone nor carrying the earlier record forward
stands in for it. It is a request to the summarising model, not a guarantee;
`/pin` keeps a note verbatim. Past 1000 characters it is cut, and you are
told. A credential in it is held like one in a message.

Not every "too long" refusal needs that. When the provider says the input
fits but input plus `max_tokens` does not, and gives the numbers, the
request is sent once more with `max_tokens` cut to the room left, and
later calls to that model stay within it. Nothing is summarised and the
threshold stays where it was. This needs room for a useful reply: at
least 4k tokens, or an eighth of a window under 32k, and never under 1k.
With less than that, or a message that does not state the numbers
exactly, the history is compacted as above. The wordings read are
Anthropic's, OpenAI's and OpenAI-compatible servers', vLLM's and Hugging
Face TGI's.

The summary request itself can be too large, as when a session is moved
to a model with a smaller window. It is then made again from a transcript
of the history with tool calls and results cut short, without tool
schemas, sized to the window the error names or the model is known to
have, and if need be once more at half that size. A notice says the
summary was made from a shortened transcript. The archive still holds the
full text.

A summary is the last resort. Before paying for one, old tool results are
deduplicated and trimmed, and then condensed into one-line
placeholders in attention order (a command re-run later goes first, then
results nothing came back to, and a file the model kept editing last) that still say what the call was and how it went (`bash "go
test ./..." → exit 1; last line: FAIL pkg`, `read_file a.go: 400 lines
were shown`) with the archive id for the full text, until the history is
down to half the threshold. Most of the time that is enough and no model
call is made. When a summary call does fail (rate limit, outage), no
summary is attempted for ten minutes; pruning carries the session
meanwhile. Token estimates use character classes (letters, digits and
symbols, non-ASCII) rather than a flat bytes-per-token guess, which is
what keeps the threshold honest on code.

The summary itself is not a prose note. It is a typed working-memory
record: the harness fills in exactly what it observed in the messages
being condensed (files edited with a hash of their content now, files
read, commands run with their last exit code and run count, the last
verification result), and the model only maintains the parts that need
judgement: goal and constraints, decisions, approaches ruled out, facts
about the codebase, open questions, and next steps. The model gets the
previous record and updates it rather than summarising from scratch, so
the record does not drift from compaction to compaction, and a model
that answers in prose anyway has its text kept as notes. The eval
switch `working` restores the old prose handoff note for comparison.

Compaction also puts the working set back: each file the model had read in
full and has not changed since (newest first, at most 8 files and about
12k tokens), as numbered lines taken from disk at that moment, so the next
step does not re-read them. A file too big for the budget gets a stub with
its size and, where a grammar knows the language, an outline of its
definitions with line numbers. Those paths are left out of the "Already
read" list. `JANETCODE_OFF=workingset` turns it off.

When old tool results are condensed to one-line placeholders, a result that
was an error keeps its first 200 characters in the placeholder, so the model
still knows what failed and does not repeat the attempt.
`JANETCODE_OFF=pruneerrors` turns that off.

Compaction can be tuned per model with `compaction_policies`, keyed by
model-id glob (provider prefix ignored, most specific glob wins). There
are no built-in entries:

```json
{"compaction_policies": {"deepseek*flash*": {"threshold": 48000, "min_floor": 6000, "lean_context": true}}}
```

`threshold` is the token count at which compaction runs for a matching
model (an explicit `compact_at` still wins), `min_floor` replaces the
estimate of the smallest threshold the agent honours, and `lean_context`
(default false) adds one line to the system prompt saying the window is
small, so the model prefers searching and reading with offset/limit over
whole-file reads, without doing less work.

The facts in that record are then held to the calls the harness watched,
the way a turn's verdict holds the final answer. A fact that says the
tests pass is judged by the last check that ran; one that says
`parse_row is defined in ledger/parse.py` by the file as it is now; one
that names a command in backticks by that command's last run. A fact
with evidence ends with a pointer, `(evidence: ctx-14, call 7)`, that
`expand_output {"id":"ctx-14","grep":"7"}` resolves; one nothing showed
becomes `unverified: …`; one the evidence contradicts (tests said to pass
whose last run was red, a name no longer in the file) is dropped, with a
notice. Facts of any other shape (judgements, descriptions) pass through
as written. A subagent's report gets the same check against the
subagent's own calls before the parent reads it (its transcript is
archived so the pointers resolve, and only when the report claims
something checkable), and the summary a spec review ends on gets a
notice for what it claims that no call showed. None of this calls a
model, and none of it runs in a session that never compacts or delegates.
`JANETCODE_OFF=claimcheck` turns it off.

Numbers in the answer get the same treatment as "tests pass". A number
with a unit that says what it measures — "40% faster", "2x", "allocations
halved", "120 ns/op", "coverage 85%", "4.2 MB" — is held against the
session's commands: it needs a measurement of its kind (a benchmark or a
`time`/`hyperfine` run, `-benchmem` or a profiler, a coverage run,
`ls -l`/`du`), run after the last edit, whose output holds the number;
a change ("40% faster") needs a run before the edits and one after whose
numbers give it, or a `benchstat`/`hyperfine` comparison that states it.
A `benchstat` whose every delta is `~` backs nothing. Numbers nothing
backs are named in a notice beside the answer ("unverified numbers in
the answer: "40%": no benchmark or timing run in this session") and on
the session log; hedged numbers ("could be 2x faster"), durations with no
word about speed ("125 tests pass (0.2s)"), versions and counts are left
alone. It calls no model; `numeric_claims_nudge` adds a send-back, and
`JANETCODE_OFF=numclaim` turns it off.

Edits are refused when a file changed on disk since the agent last read
or wrote it (you edited it, a formatter ran, another session touched it):
the model is told to read it again. Files it has never read are not
checked; the edit coach handles those.

Tool results longer than 24 KB (12 KB for commands, 8 KB for listings and
greps) never reach the model whole: the full text
is archived under an id such as `ctx-12` (per project, 8 MiB, oldest
evicted) and the model sees the first and last part plus the id. The
`expand_output` tool pages through an archived result, greps it, or greps
every archived result, so a truncated build log or grep can always be
recovered instead of rerun.

An MCP server that exposes more than six tools has them registered
*deferred*: their schemas are not sent with every request. The model sees
their names in the `tool_search` description and loads the ones it needs
by keyword, after which they stay available. The `task` subagent tool takes
an optional `tools` list so a narrow job gets a narrow toolset.

## Scope contracts

When the first edit of a request lands, janetcode infers the request's
expected blast radius from its own words: the files and directories it
names (and, one level down, those named by a document it points at, such
as "read BRIEF.md"), widened to the rest of each named file's directory,
the files that import it, and the tests whose names carry its stem. A
file the session itself created is left out, so a new module importing a
named one does not widen the scope. Nothing is refused. The first edit
to each file outside the scope is recorded on the session log as a
`scope` notice carrying the reason the model gave for the call (its
provenance intent), or "no justification given". Dependency manifests
and lock files (`go.mod`, `package.json`, `Cargo.lock`, ...) are counted
apart, neither in scope nor out. A request that names no file has no
contract and no creep figure.

A headless run's result object carries it as `scope`: what the task
named, how many files the contract covers, how many the run edited, the
ones outside with their justification, and `creep`, the share of the
non-incidental files edited that fell outside. The config key
`scope_justify` asks the model for a reason when an out-of-scope edit
stated none (see [Configuration](configuration.md)).
`JANETCODE_OFF=scope` turns all of this off.

## Failure dossier

A headless run that fails (an error, or a last turn whose verdict is
`check failed`, `not demonstrated` or `vacuous`) leaves a hand-off beside
its session log, `<id>.dossier.md`, and carries the same content in its
result object as `dossier`:

- the smallest reproduction: the last red check, narrowed to the tests
  it named when the runner's one-test form is known (`go test -run`,
  pytest node ids, `cargo test --exact`), with an output filter such as
  `| tail -5` dropped; anything more compound is given as it ran;
- the hypotheses tried: each batch of edits between two checks, with
  the intent the model gave for it and the check after it as the
  evidence (`ruled out`, `worse` when more tests failed than before,
  `held`, or `unchecked`);
- the last red output, tail-clipped;
- the best state reached, when an earlier check had fewer failures than
  the last one: the change it came after, the changes made since, and a
  `--what-if <id> --from-turn <n>` line that replays the session to that
  turn.

It is folded from what the session already recorded, with no model call
and nothing rerun, and written to the data directory, never into the
project. A run that changed nothing and checked nothing leaves none. A
confirmed CONFLICT is a finished run and leaves none either.
`JANETCODE_OFF=dossier` turns it off.

To find where a test that fails now started failing inside a session,
see `--why-broke` in the [command line reference](cli.md).

## What if: replaying a session with one thing changed

`janetcode --what-if <session id or path> --from-turn <n> [--model <m>]
[--off <names>] [--deny <rule>] [--prompt "<text>"]` answers "what would
have happened if..." for a session that already ran, without redoing the
turns that already worked and without touching the real project tree.

The mechanism is the same recorded-start state `/eval keep` uses (see
[evals](evals.md#keeping-a-session-as-an-eval)): the session's first turn
recorded the commit `HEAD` pointed to and a snapshot of the work tree at
that moment, and `--what-if` checks that state out into a fresh, isolated
git worktree. Turns before `--from-turn` are then re-executed there
against the model's own recorded replies — the same cassette
`--replay` reads, so no tokens are spent and no API key is needed for
that part — with every tool call actually run for real against the
worktree, so the tree reaches exactly the state it had right before the
turn being changed. From `--from-turn` on, the session's remaining user
prompts run **live**, against whatever was asked to change:

- `--model <m>` — a different model (the session's own model otherwise);
  `--provider` selects the backend the same way it does for any run
- `--off <names>` — an ablation, disabling named harness behaviours for
  the live part only (the same names `--eval-off` and `JANETCODE_OFF`
  take, e.g. `--off coach,repomap`)
- `--deny <rule>` — an extra permission-deny rule for the live part
  (comma-separated, same syntax as the ordinary `--deny` flag); it wins
  even though the run auto-approves everything else
- `--prompt "<text>"` — replaces the recorded prompt of the turn named by
  `--from-turn`; every prompt after it is still the session's own

Every tool call in the worktree is auto-approved without asking — safe
because the whole run, replayed and live alike, takes place in a worktree
that is thrown away afterward (`--what-if-keep` keeps it instead, and
prints where).

At the end it prints a comparison between the session as it actually
happened and as it happened with the change applied: where the two first
diverge (the first tool call, at or after `--from-turn`, that uses a
different tool or acts on a different target — file, command, URL — or
that only one side made, with both shown; calls that did the same thing
with differently phrased arguments are counted, not reported as the
divergence), a verdict per turn on each side
(see [what a turn actually demonstrated](interface.md#what-a-turn-actually-demonstrated)), which files each
side touched and by how many lines, a run of the project's own
[verify commands](evals.md) in the resulting worktree, and tool calls,
tokens and cost — split into what the whole session would have cost
against what this run actually bought new, since the replayed turns spend
nothing. It exits 0 whether or not the two runs agree; `--json` writes the
same report as one JSON object instead of prose, for a script.

```sh
janetcode --what-if 20260911-153001-4f2a --from-turn 4 --model claude-opus-5
janetcode --what-if 20260911-153001-4f2a --from-turn 2 --off coach,repomap
janetcode --what-if 20260911-153001-4f2a --from-turn 3 --prompt "fix it without touching the public API" --json
```

`--what-if`'s live agent is the same minimal, real (not read-only) tool
set an eval run uses (core file and shell tools, search, `expand_output`,
a todo tool and code execution — see [evals](evals.md)) rather than a
real session's full tool set: no MCP, no hooks, no memory or skills, and
none of the job/terminal/fetch/subagent tools a session normally carries.
That keeps a comparison about the change under test rather than about
which of the product's own features happened to be wired up, the same
reasoning eval runs are built on; when the original session actually used
a tool outside that set, the report says so, since the live part cannot
behave the same way past that point for a reason that has nothing to do
with what was asked to change. Files changed is folded from `write_file`
and `edit_file` records only (the same ones `/undo` and `--proof` keep):
a file a bash command edited directly does not appear on either side, a
symmetric gap the report also notes.

`--what-if` refuses clearly, before spending anything, when: the session
has no recorded start state (it predates this feature, predates the
repository's first commit, or began outside a git repository — the same
condition `/eval keep` reports, with the same `--base`-shaped fix not
available here since there is no task to keep); `--from-turn` is out of
range, or the recording has fewer turns than it names; or no provider is
configured for the live part.
