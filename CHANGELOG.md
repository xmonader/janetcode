# Changelog

User-visible changes. Commit-level detail is in `git log`; the reasoning
and measurements behind each round are in `docs/notes/history.md`.

## Unreleased

### Holes in the sandbox and the deny rules

- A sandboxed command could leave settings that ran a program outside the
  sandbox at your next git command: in a repository it made where there was
  none, through `.git/commondir`, behind a `.git` that is a link, or in a
  directory granted with `/add-dir`. All are put back now, and so are those
  of submodules and of repositories added with `git add`.
- Deny and ask rules on commands see behind `eval`, `trap`, `watch`, `su -c`,
  `flock`, `find -exec` and `git -C dir`, and a plain rule such as
  `bash(rm *)` now sees behind what only `cmd:` rules did: `/bin/rm`, `sudo`,
  `env`, `sh -c`. With such a rule, `find . -exec rm {} +` still deleted files.
- `/import-claude` brings a denied `Read(.env)` over as `*(read:**/.env)`. As
  `read_file(.env)` it left `cat .env` free. If you imported such rules
  before, run it again: the new ones are added beside the old.
- The sandbox hides the files that deny rules such as `*(read:**/.env)` name.
  A script could read them, because only the command line was looked at.
  Landlock cannot hide a file; `/sandbox` says so.

### A quieter screen

- A call that only looked at something (a file read, `grep`, `ls`, `git log`,
  `sed -n`) is one row with how much it found: `84 lines`. A command that ran
  something adds its last line, a failure its last eight. `ctrl+o` or a click
  shows the rest.
- Thoughts, calls and one-line notes are one list, without the boxes, side
  bars and gaps that broke it up. Blank lines stand only around messages.
- Lines meant for the model, about shortened output or a better tool, are no
  longer shown, in the terminal or the web page.
- The status line has two figures: what was spent and how full the context
  is. Token counts and the cache rate are in `/usage`.
- The model list shows names in full and in plain text, with only the
  highlighted one in colour. A provider that did not answer is one line.
- Plan steps are marked `✓`, `▸` and `○`; `--plain` keeps `[x]`, `[>]`, `[ ]`.
- Errors in the monokai theme no longer have the colour of its headings.
- A note printed while the model is writing no longer cuts its sentence in two.

### A smoother terminal

- A screen update appears at once. It could be seen half drawn, with the new
  top over the old bottom, in terminals that support synchronized output.
- Only what changed is sent: a wheel notch costs about 1 KB instead of 16, and
  a streaming answer 6 KB a second instead of 111. Over SSH it is easy to feel.
- Typed letters show up sooner, and answers stream in smaller steps.
- A fast wheel or trackpad no longer types `[<65;40;15M` into the prompt.
- Opening a dialog leaves the status line and the input where they are.
- Your messages, dialogs and the status line have quiet
  backgrounds mixed from your terminal's own, and the highlighted row of a
  list is a bar. They are left out with sixteen colours, `NO_COLOR` or
  `--plain`.

## v0.5.0 (2026-12-29)

### Windows

- Commands, hooks and checks run through the bash of Git for Windows, which
  is what models write for. PowerShell is used only without Git.
- Stopping a command also stops everything it started.
- Quotes, backslashes and paths such as `/c/Users` reach bash as written, and
  the safety checks read them as the places they are.
- A check run on a throwaway copy stays in the copy. Written with forward
  slashes, the project's path led it back to your own files.
- Explicit file mode, `/undo` and the proof notes work when the project was
  opened through a link.
- Reverting a hunk keeps a file's line endings.
- A finished background run no longer keeps its session from being deleted.
- The test suite passes on Windows. Missing there: the sandbox, the terminal
  in the web page and the approver model.

### Spending caps and subagents

- The spending record is kept when it cannot be read for a moment. It started
  over at zero, which gave back the whole cap.
- Subagents started at the same instant no longer share a temporary file. One
  of them could lose its work.

### Easier on screen

- The command palette (`alt+p`) opens on what people come for, in plain words
  with the command beside it, and also finds things by what they are for.
- A permission prompt lists its choices one per line, saying what each allows;
  `↑`/`↓` and `enter` pick one. Enter no longer answers as the prompt appears
  or over an unsent message.
- A new conversation starts with where you are, the model, three things to
  type and how to take a change back. The permission mode is a badge at the
  left of the status line, and the row above the input names the keys that
  matter right now.
- Tool calls have a coloured edge and end their line with the time, and with
  `failed` or `denied` when that is what happened. Copying leaves the edge
  out. Dialogs keep the conversation in view, dimmed, behind them.
- A verified turn ends on one line that says `/undo` takes it back. Tokens
  paid for twice are a warning in plain words.

### Offline

- `JANETCODE_OFFLINE=1` now also stops the daily update check and the download
  of the model price table.

### Providers

- A saved provider and its keys can be removed from inside the app: `ctrl+d`
  on it in `/connect`, or **Remove provider** in the browser's dialog.
- Model and provider search forgives: `cldsnt` or `sonet` finds sonnet when
  nothing matches as written. A new model id typed in full is still used.

### Found by comparing with izmil (2026-12-27)

- A deny or ask rule about paths holds for what the shell makes of a name:
  `cat .en*`, `cat .{env,x}` and `cd secrets && cat key` got past
  `*(touches:**/.env)` and `*(read:secrets/**)`. A command that reads a file
  whose name cannot be told beforehand (`cat "$f"`) asks when there is such a
  rule, also under `/yolo`. An allow rule with `read:` no longer covers one.
- Commands in the sandbox cannot read keys and logins (`~/.ssh`, `~/.aws`,
  janetcode's own config and others; the list is in the security chapter).
  `gh` and `npm publish` need to run outside it now. Landlock cannot hide
  files, and `/sandbox` says so there.
- `/add-dir` and `--add-dir` refuse the whole disk, your home directory or one
  above it, and janetcode's own directories. A session that had added one of
  these resumes without it.
- The fetch tool sees the IPv4 address inside a NAT64 or 6to4 one, so
  `[64:ff9b::7f00:1]` counts as this machine.
- The checks at the end of a turn wait, up to two minutes, for a fork that is
  changing files. They ran over half written files and sent the model back.
- `read_file` reads compressed PDFs without `pdftotext`.
- The last prompt and its reply stay on the terminal when the interface ends.

### Problems found in one long session (2026-12-27)

- Tool results are kept whole until the model has been sent them. A batch of
  file reads over about 12,000 tokens could be cut to 2 KB each first, and the
  model read the same files again until the turn was stopped as stuck.
- A model whose context window is in neither the config nor the provider's
  list takes it from the downloaded rate table. `mistralai/mistral-5-flash`
  now compacts at 200k tokens; it used the 80k default.
- A subagent can call the tools it loads with `tool_search`. They were loaded
  into the main session, and the subagent got `Unknown tool "grep"`.
- When the model says "verified" over a failed check, the correction names the
  check, its exit code and the first line that says what failed.
- A Python here-document that only edits files is no longer refused because
  its text holds a word such as `poweroff`. One that could start a process is
  judged as before.
- `mkfs`, `mkfs.*` and `mkdosfs` may print help and format one plain image
  file. `mke2fs` and `mkdosfs` on a device are now refused; they were not.

### Finding things without knowing their names

- Typing `/` shows ten commands instead of twenty-five. The others are all
  still there.
- The menu finds a command by what it is for: `/errors` offers `/lsp`,
  `/steps` offers `/trajectory`. `/help <your own words>` finds more too.
- After a long turn janetcode mentions, once per project, that `/trajectory`
  shows every step it took.

### Fewer settings

- `/settings` opens on ten settings in plain words. Press `a` for all of them.

You no longer have to choose. What helps is on for everyone, and what did
not is gone.

- A config file may still name a setting that no longer exists. janetcode
  starts anyway and names the skipped keys once. Permission, network and
  spending rules, a mistyped name for one of them, and managed policy files
  are refused as strictly as before.
- These were already on and can no longer be turned off: short tool list,
  CONFLICT reporting, running checks before the first edit, hints, proof
  notes, quota status, resuming after a usage limit, showing the plan,
  loading `.envrc`, keeping the machine awake, thinking and reasoning replay.
- These are now on for everyone:
  - a file you read says which lines were written on purpose;
  - old tool results are trimmed once the prompt cache has expired;
  - tests written in a turn are also run against the old code;
  - checks the model ran and saw pass are run again after later edits;
  - the Anthropic prompt cache is kept warm, within your spending caps (a
    warm is a small billed request);
  - when tests are red twice in a turn, you are told which change did it;
  - changes you make to the plan file during a session are sent to the model.
- These are removed: intent reasons on every tool call, the second review of
  a finished change, the check of names in a plan, the tool that shortened
  history, the context size line, outlines in place of large files, looking
  up names before the first request, probe memory, the check of which model
  answered, effort control, the nudge after stale checks, sending unmeasured
  numbers back, questioning edits outside the task, confirming memory, and
  suggested next prompts with `/followup`.
- `--session-ref probes` and `/memory confirm` are removed with them.
- You are still told about numbers with no measurement behind them and about
  files changed outside the task. Memory learned from untrusted content still
  waits for your approval.
- The daily update check can still be turned off with `"update_check": false`.

## v0.4.0 (2026-12-26)

The short version:

- Ask for a team of named agents in plain words, with a role and a model for
  each, and a coordinator if you want one.
- Say which model does a side job the way you would say it aloud.
- Review changes side by side, pause a turn, edit and reorder waiting messages,
  and hold a side conversation that leaves no trace.
- Follow and drive a running session from the browser.
- A website that takes you from installing to a first change:
  <https://xmonader.github.io/janetcode/>.
- Two security and safety rounds over the whole program. Subagents that edit
  now run their commands inside the session's sandbox.

### Website (2026-12-26)

- Four steps to a first change, short answers to common goals and a reference at
  <https://xmonader.github.io/janetcode/>.
- `/permissions` no longer says that protected paths ask in every mode:
  "Allow all" waives them, as it always has.

### Agents you can name (2026-12-26)

- Agent teams: ask in plain words ("Maya coordinates, Ada writes the fix, Rex
  reviews it and can send it back") and named agents with their own roles,
  models and tools hand the work to each other. They share one checkout, one
  edits at a time, and the changes come back as a patch. The order is fixed, or
  one member coordinates. Rounds, cost and time are limited.
- `/team` shows, pauses, resumes, stops and messages the team, dismisses or
  retries a member, and saves a team as a file to run again.
- Fixed: an editing subagent's commands now run under the session's sandbox,
  with its own checkout as what they may write. They ran outside it before.
- An editing subagent's command that would change the project itself, not its
  checkout, is refused.
- A subagent's model can be named the way people say it ("scout on glm 5.3
  flash"). A name that fits several models, or none, is an error listing the
  closest ones; it never runs another model instead. The report names the
  model that ran when it is not the session's.
- `model_aliases` in the config, or `/config model_aliases.fast=<id>`: your
  own names for models, usable for any subagent.
- A bare model id that no configured provider is known to serve is now an
  error in agent profiles and personas too; list it in the provider's
  `models` if the server does not.
- Fixed: the managed `allowed_models` and `allowed_providers` now hold for
  subagents.

### More from the other coding agents (2026-12-26)

Safety:

- A message holding an unmistakable credential (a vendor key, a private key,
  a token in a header) is held before it is sent: keep the value private as a
  session variable, redact it, send it as is, or go back and edit. Covers
  prompts, queued and steered notes, `!command` and `@file` contents, in the
  terminal and the web UI.
- A hook can block when it breaks: `"on_failure": "block"` on `pre_tool`,
  `permission_request` and `user_prompt` refuses the action if the hook
  crashes, times out or answers nonsense. Without it a broken hook is still
  ignored.
- `approver_model` (off by default) lets a cheap model approve low-risk
  commands in `/auto`, one call at a time. Code decides first what it may be
  asked about; every doubt is yours to answer. See the security page.
- Web: typing in the composer can no longer answer an approval, a question or
  a secret request that appears meanwhile. `y` `a` `r` `n` `c` work only with
  the card focused. "Deny and say why" (`w`) tells the model the reason;
  credentials in it are redacted, in the terminal too.
- Web: Retry carries the failed turn on, as `/retry` does, instead of sending
  the prompt again, and still works after a reload.
- Web: Up and Down recall prompts only from the first and last line and keep
  an edited one; Enter while composing with an input method does not send; on
  a touch screen Enter is a new line; Esc over a draft stops the turn only
  when pressed twice.
- Web: a diff of many files has a file list, headers that fold each file and
  "reviewed" ticks that clear when the file changes. Generated, lock, vendored
  and very large files start folded and say why. Big diffs open much faster.
- Web: a big paste is a chip that opens, edits, goes back to text or is
  removed. The model gets exactly the pasted text.
- Web: text selected in tool output, a diff or the terminal can be added to the
  prompt, by button or `Alt+A`, under a line that says where it is from.
- `@path` inside a code fence or a `> ` quote attaches nothing: quoted output
  must not choose which files are sent.
- Web: a live session that finished or failed while you were not looking says
  "not read" until you open it; "Mark all read" clears them.
- Web: steering text that starts with `!` is sent the way the credential card
  was answered.
- Web: the header and tab title count other live sessions that need you, and
  `Alt+N` goes to the next.
- What a `!command` prints has its credentials hidden, on screen and in what
  the model gets. `!!command` still shows them, to you only.
- A subagent's tool calls go through your `pre_tool` and
  `permission_request` hooks. Before, a command a hook refused ran if the
  model delegated the job, to a fork working in your own files included.

Long and interrupted work:

- A command that reaches its timeout goes on as a background job instead of
  being killed, and the model gets its job number and output so far. At most
  three at once, each stopped after an hour. A timeout shorter than the
  default is still a hard stop, as are servers and sandboxed, `/ssh` and
  `/docker` commands. `-p` does not wait for such a job.
- `/retry` carries on a failed or cancelled turn without sending the prompt
  again or repeating finished tool calls.
- A request refused only because `max_tokens` did not fit beside the input is
  sent again with less, where the history used to be compacted.
- Compaction works when the history no longer fits the summary request: the
  summary is made from a shortened transcript.
- The model can search and read this project's earlier sessions ("how did we
  fix the flaky test?"). The `sessions` tool is loaded only when asked for;
  `JANETCODE_OFF=sessionrecall` removes it.
- `/side` in the terminal holds a side conversation: it starts from this one,
  can only read, and leaves no trace. `/side keep` brings its last answer
  back.
- `--web` runs up to four more live sessions beside the current one, each in
  its own process, and the sidebar shows which is working or needs you.
  `--max-cost` applies to each session on its own.
- `/plan approve fresh` carries the approved plan out in a new session that
  holds only the plan, so the work does not send the planning along. The
  planning session stays saved, and its spending counts towards `--max-cost`.
- `/compact <what to keep>` tells the summary what to keep in detail.
  `pre_compact` hooks get it as `custom_instructions`.
- `/pause` holds a running turn before its next model call, and again lets it
  go on with the conversation unchanged. The web page has a Pause button.
- The web page offers the files a turn made for download, with previews of
  images, and a Download button beside Copy path. Credential files are never
  offered, nor anything outside the session's directories.
- `/loop --isolated` runs each firing in a fresh read-only subagent, so it
  does not send the conversation again.

Terminal:

- Undo and redo in the prompt box: ctrl+_ (ctrl+- or ctrl+/) and ctrl+y.
- alt+up and alt+down jump between prompts in the transcript.
- `!!command` runs a command without sharing it with the model.
- `!vim`, `!git rebase -i`, `!htop` and the like get the whole terminal;
  `!-i <command>` gives it to any other.
- `/copy 2` copies an earlier reply, `/copy out.md` writes the last one to a
  new file.
- `/skills off <name>` turns a skill off (`disabled_skills`).
- New tabs and splits open in the session's directory (OSC 7).
- The mouse works again after a visit to an external editor.

Web:

- Copy a file's path, or open it in VS Code, Cursor or Zed at the changed
  line, from changed files, tool cards and `/diff`. Open shows only when the
  browser is on the same machine.
- A mark for each prompt beside the transcript; `p` and `n` step between them.
- `/diff` side by side, with the changed words marked.
- A background run started from the dashboard keeps `--max-cost`, the other run
  limits, `--add-dir` and the model in use. It ran on the default model with no
  spending cap.

Evidence:

- `test_contrast`, off by default: runs a turn's new tests against the code
  as it was before the turn, and says when they pass there too.
- `--eval-compare` shows in how many runs the feature under test acted.

### Terminal and web interface (2026-12-26)

- `/diff view` opens a full-screen diff viewer in the terminal: file list,
  hunk navigation, split view, reviewed marks, a comment on any line, and
  revert of one hunk after a confirmation. `/diff view <base>` shows,
  read-only, the work tree against the merge base with a branch.
- In the web UI, click `+` beside a line of the `/diff` sheet to comment on
  it; a tray sends or discards the drafts. The sheet now compares with HEAD,
  so staged changes show too.
- Messages waiting behind a turn can be edited, removed, reordered or sent
  now: a list in the web UI, `/queue` in the terminal.
- Select part of a reply in the web UI and press Quote to put it in the
  composer.
- A running command shows its last lines while it works, in both front-ends.
  Display only: the model is sent nothing more.
- When a plan's usage limit stops a turn and the provider says when it
  resets, janetcode waits (24 hours at most) and continues it. Esc or a new
  prompt cancels; `limit_resume: false` turns it off. A used-up plan window
  is no longer reported as an account that needs topping up.
- The machine is kept from idle sleep during a turn (`systemd-inhibit` on
  Linux, `caffeinate` on macOS); `keep_awake: false` turns it off.
- `.janetcode/worktree.json` names files to copy into a new worktree and
  commands to run when one is made or removed. It does nothing until the
  project is trusted (`/trust full` or `/worktree trust`), and is asked about
  again when it changes.
- Esc Esc lists earlier prompts to edit and resend, rewinding the
  conversation alone or the files with it. `/checkpoints` is its last row.
- Up on an empty prompt brings back text ctrl+c cleared; alt+z stashes the
  draft and takes it back, `/stash` lists the stashed ones.
- `@` finds files anywhere under the working directory by fuzzy match.
- Shift+Enter inserts a newline in terminals set up to send it as its own
  key sequence; the manual says how.

### Ideas from Maki (2026-12-24)

- Cancelling a running command or script no longer throws away what it had
  printed: the model gets it, marked partial. A cancelled check is recorded
  as cancelled and never counts as a pass.
- A subfolder's `JANETCODE.md`, `AGENTS.md` or `CLAUDE.md` is sent the first
  time a tool call touches that folder, without changing the system prompt.
  Not from vendored or ignored folders; `--safe-mode` or
  `JANETCODE_OFF=subinstructions` turns it off.
- Path-scoped rules, skills and those subfolder files are sent again after
  `/new`, `/clear`, `/resume`, a compaction or `/undo` takes them out of the
  conversation. Before, a rule silently stopped applying.
- A read-only subagent cut off by an exit or crash can be continued after
  the session is resumed, with `task continue=<id>`. Only unfinished ones
  are saved, beside the session. Subagent ids are no longer reused after a
  restart, and `/resume` reports the attempts of the session it opened.
- `/recover` continues such a subagent instead of running its call again,
  and answers an interrupted call once when subagents were left behind; it
  used to add a second result.
- `read_file` takes a negative `offset` to read from the end of a file.
- Experimental, off by default: `outline_reads` answers a whole-file read of
  a long source file with an outline of its definitions; asking again
  returns the text.

### From the other coding agents (2026-12-24)

Costs and the prompt cache:

- Calls to DeepSeek's own API are priced at the rate of the hour they ran.
  Off-peak is half price, and every call was counted at the peak rate,
  `--max-cost` included. `/usage` says when the peak rate applies.
- `--off-peak-by`, `--off-peak-estimate` and `offpeak.json` know DeepSeek's
  current window: peak is 01:00-04:00 and 06:00-10:00 UTC on weekdays,
  except Chinese public holidays.
- `/usage` shows what is left of a Z.ai, Kimi, DeepSeek or OpenRouter plan or
  balance and when it resets. The terminal's status line shows the current
  provider's and warns at 80% and 95%; `"quota_status": false` turns that
  off, and `JANETCODE_OFFLINE` stops every such request.
- A large session says when the next message will re-send it uncached: after
  the prompt cache expired, or after a model or effort switch.
- A request carries the newest 100 images, or fewer when the server states a
  lower limit. Older ones become a one-line note; the session keeps them.
- New `cold_prune`, off by default: trim old tool results at the start of a
  turn once the prompt cache has expired. Over 212 recorded sessions it
  would have acted once, on 0.1% of all prompt tokens.

Models:

- `/effort` and `"thinking": false` work on the DeepSeek, GLM and Kimi hosts,
  per model, and `/effort` says what is sent. A config that already had
  either set starts sending it there.
- The suggested next message, titles, recaps, commit and PR drafts, memory
  extraction and `/undo about` ask for no thinking. On GLM 4.7 thinking
  used up the suggestion's 64 tokens and the suggestion came back empty.

Approvals:

- Writing toolchain settings that choose what a build runs (cargo, yarn,
  pnpm, bazel, maven, mise, bun, the gradle wrapper), commit-hook configs,
  `.envrc`, `sshd_config` or `sudoers` asks in every mode but Allow all, as
  does a protected write through a link whose target does not exist yet.
- So does a git command that skips hooks (`--no-verify`, `git commit -n`,
  `core.hooksPath`, `HUSKY=0`, `SKIP=` and the like), even under a saved
  `bash(git commit *)` rule.

Working with it:

- A bare `/` and `/help` list 25 everyday commands, with your own after them
  in the `/` menu. Typing searches every command, and `/help all` lists them.
- `rename_symbol` renames a symbol and every reference to it through the
  language server in one call, with the approval, protected paths and undo of
  any edit (`JANETCODE_OFF=rename`).
- `--watch-ai` (config `watch_ai`): save a comment ending in `AI!` in your own
  editor and the running terminal session does what it asks; `AI?` asks a
  question.
- `/diff comment <file:line> <text>`, `/diff comments`, `/diff drop` and
  `/diff send`: comment on lines of the diff and send them as one message.
- A `ctrl+s` note ends the model's wait on a background job at once; the job
  keeps running.

### Second review of the hardening round (2026-12-24)

- Sandbox: a command could rename a write root's parent directory, put a
  link there, and have the next command write wherever the link led
  (Landlock, docker, and bubblewrap with a relative link). Each command now
  checks that every root still is the directory that was granted and is
  refused otherwise; `/add-dir` grants it again. The file tools and a
  resumed session hold to the granted directory as well. Under docker,
  `.git/hooks` stays protected when a granted link is repointed.
- The test integrity check replays only the test runs of a line. It ran
  `npm publish && npm test` or `go run ./cmd/migrate && go test ./...` a
  second time whole.
- It also sees a test weakened in an amended commit, in a repository's
  first commit, or beside `git stash list`, `git reset` without `--hard`
  and `git checkout -b x 2>&1`. Still not seen: a weakened test committed
  in the same command as a real `git pull --rebase`, merge or stash.
- A project reached through a link keeps the approvals, memory and prompt
  history recorded under the link's name, and `/cd` through one finds the
  sessions there.
- A program that reads its input on another thread (Python threads) gets
  its question answered or end-of-file, not a wait until the timeout.

### Features measured on real cases (2026-12-22)

- `--why-broke` works on a session that began outside a git repository or
  before the first commit. Its start is rebuilt from the tree as it is now
  with every recorded change rewound, and the report says so. It refused
  these sessions before.
- `localize_failures` works for pytest as well as `go test`, and in a
  directory that is no git repository. On planted one-operator bugs among
  harmless hunks it named exactly the broken hunk in 39 of 39 Go cases
  (12 packages of this repository, 14 s on average) and 26 of 26 Python
  cases (two real projects, 3.9 s). Still off by default: whether it saves
  the model work is not measured.
- `/tour` cuts a hunk over 40 lines and names the hunks past 400 lines
  without their lines; `/tour all` prints everything. A file it cut stays
  unread in the comprehension-debt meter. One recorded turn's tour was
  13,122 lines.
- `subagent_merge` merges two edits of one declaration when at least ten
  unchanged lines are between them, and keeps the standard library's
  imports in their own group. Over the 468 files both sides of this
  repository's merges changed, 205 merge instead of 133.
- `diff_fuzz` runs the compared code in a bubblewrap sandbox with no home
  directory, no network and only its throwaway copy to write to, and does
  not run without one. It calls the changed functions for real with
  invented inputs, and used to do so unconfined, even for one that deletes
  the path it is given. A function whose source is seen to reach files,
  programs or the network is left out before that. It now also compares
  unexported functions, methods, `main` packages, and arguments and
  results of the package's own structs. It stays narrow: 12 of this
  repository's last 52 refactor and fix commits have a function it can
  call.
- On an ssh host, the private file that hands session secrets to a command
  is removed after a minute when the command never arrives (a dropped
  connection, a cancelled turn). A command that arrives later than that says so and
  does not run. It used to stay on the remote disk. It is
  kept in memory where the remote has `/dev/shm`.
- A rate limit that does not say how long it lasts is waited out for up to
  three minutes, as one that does already was. It used to end the run after
  two quick tries, about a second, in the middle of its edits: Z.ai's coding
  plan answers that way as soon as a few sessions run at once. With
  `fallback_models` set, the next model still takes over at once.
- `--session-ref save` counts its 1 MB as git stores a session, compressed.
  Of 77 real sessions 76 are now saved whole (it was 70) and none is
  refused (it was 4, the longest ones).
- `localize_failures` leaves a `src` that is itself a Python package off the
  path, and a pytest that cannot start no longer counts as tests passing.
- `/whybroke` rebuilds a deleted script with its executable bit.
- A number after `->` or `=>` is checked again as a measured claim.
- `read_blame` notes a single changed line too. In 128 live sessions asked
  to simplify a module, an earlier fix survived in 46 of 64 with the notes
  and 34 of 64 without (docs/notes/feature-evaluation.md).
- Started in a directory reached through a symlink, janetcode works on the
  real path. Git names files by it, so explicit file mode put nothing back
  there, `/undo` missed files, and proof notes were not written; on macOS
  any project under `/tmp` or `/var` was one. Sessions recorded under the
  link are still found by `--continue`. A trust decision recorded under the
  link is asked for once more.
- With a `TMPDIR` that is a symlink, the bubblewrap sandbox starts; every
  sandboxed command failed.
- An allow rule for a directory that is a system symlink (`/bin/*` on most
  Linux systems, `/etc/*` on macOS) covers the files in it. It covered none.
- A program slow to start keeps its input until it asks for something. One
  look at it between two states closed the input, and a prompt such as
  `npm init`'s was answered with nothing.
- The web page's TODO suggestion works on macOS.
- Explicit file mode puts a file back as it was before the command. It read
  git's index after the command had run: a change the command staged was
  kept as "put back", and a file it only unstaged (`git rm --cached`) was
  deleted from disk.
- The test integrity check sees tests a shell command changed. A test
  weakened with `sed` used to pass without a word; it is now replayed as it
  was and the turn sent back, like one weakened with a file tool. The replay
  runs only the test part of the turn's command, so it no longer repeats the
  `sed`, script or `git apply` in front of it. What git itself moves (a branch
  switch, a stash, a merge, a discarded edit) is not taken for an edit, and
  a renamed test file is compared with itself under the old name. A
  fork's shell commands count too. So does a test that one command changes and
  commits, or changes on a branch it starts.
- The project's verify commands run at the end of a turn whose only changes
  a fork made. They were skipped. A change
  made and committed within one shell command is still not seen.
- `localize_failures` and `diff_fuzz` count what a shell command changed
  (`git apply`, `sed`, a formatter) as the turn's edits. They saw only the
  file tools' changes: in 24 live sessions that applied a patch and met a
  red test, localization answered in one.
- The notice on unmeasured numbers leaves budgets ("< 16 ms"), rough sizes
  ("~20 MB") and ranges ("200–400 ms") alone. All eight notices in 77
  recorded sessions were on numbers like these.

### Hardening round (2026-12-22)

Things that behave differently:
- Building from source needs Go 1.26.12. With the dependency updates this
  closes 40 known vulnerabilities the code could reach; `make vuln`
  (govulncheck) is now a release gate.
- A test run that timed out, was moved to the background, or had its exit
  code hidden by the rest of its command line no longer counts as passing.
- Text typed into a background job goes through the same checks as a bash
  command, so some of it now asks.
- Removing a worktree whose commits are on no branch needs `--force`.
- `apply_patch` takes a `*** Delete File:` style line for a header only at
  the start of a line. A context line quoting one used to delete the file.
- The shell cache replays only passing runs of known test runners, with
  options that write no file.
- A turn that has read untrusted content asks for every network command that
  names no host (`git push`, `npm install`).
- A project whose recipes, skills or other trusted files include symbolic
  links asks for trust once more, and again when what they lead to changes.
- Cached input is priced as ordinary input when the model has no known
  cache rate, and long prompts at the long-prompt rate where there is one.
- Web API: `POST /api/question` and `/api/secret` need the `id` of the
  prompt they answer, and `/api/term` needs control of the session
  (docs/manual/protocol.md).
- ACP: `session/load` of a session with a turn running fails with -32011.
- `-p` exits 1 when its output could not be written.

Permissions and approvals:
- A call that named an argument twice, or in another letter case
  (`{"command": "ls", "Command": "rm x"}`), was checked as one command and
  run as the other, past a deny rule. It is now refused; a single
  wrong-case name is read as the declared one.
- The approval prompt shows control and bidi characters, the whole command
  and its stdin, the input a hook rewrote, the warning on a long command,
  and long diff lines (ctrl+o). Typing that runs into a prompt no longer
  answers it.
- An answer in the web page cannot land on the next prompt, and a
  read-only page no longer has a writable terminal.
- The shell guard, the permission rules and the safe-read list now share one
  reader for quotes, comments and substitutions. An apostrophe in a comment
  hid the lines after it from deny rules, and so did `$((cmd); cmd)`, nested
  backticks and array subscripts. A line that cannot be read to its end is
  never a safe read, and neither is one that defines a function or hands
  arguments to a `bash -c` line.
- Here-documents are read by the same reader. A `<<` in a comment after `)`
  hid the commands on the next lines from allow and deny rules.
- A deny rule finds its command inside `{ ...; }`, `if`, `for`, `case` and
  behind `time`.
- A tag or branch name is no longer trusted in `git diff $(git describe)` or
  `$(git rev-parse --abbrev-ref HEAD)`: a clone can bring one called
  `--output=file`. Such lines ask.
- Undo keeps a file that only its group could read from everybody else.
- Protected paths see files written through quoted or `<>` redirections,
  output options (`curl -fsSLo f`, `cp -t dir`, `dd of=f`) and `{a,b}`.
- MCP: a redirect off the server's origin is refused, and tools a server
  adds later are covered by its host rules.

Lost work:
- An undo that stops part way keeps its checkpoint, and one `/redo` brings
  the whole turn back. Undo, patch moves and
  remote writes keep file modes; file names holding glob characters are
  taken literally; malformed UTF-16 is refused, not rewritten.
- A finished editing subagent keeps its changes until they are collected.
- A turn ended by a limit still records its verdict and test ledger.
- Two memories whose generated names collide are both kept; a symlinked
  `config.json` stays a symlink.
- A draft survives a question, secret, editor or dictation that ends under
  an approval; backspace deletes a paste chip only right behind it.
- `/commit` lets the repository's hooks use file patterns as usual.
- A `redis://:password@host` URL is redacted.
- A dropped model call takes back only its own text in `-p` and the SDK.

Providers, MCP, LSP, web and SDK:
- An overload reported in the middle of a Responses or Gemini stream is
  retried, and parallel calls refused for one parameter are all resent.
- An OAuth login survives a cancelled or simultaneous token refresh, a
  stdio server's last reply is delivered, and a reconnect replaces a start
  still in flight.
- A language server is no longer killed by 4 KB of stderr, or left running
  after its stream breaks.
- A page that connects gets each transcript entry once (one 70 KB answer
  was a 107 MB replay). The terminal takes pastes over 32 KB and keeps
  characters split between reads.
- An interrupt sent right behind a message cancels that message's turn, and
  cancelling an SDK prompt's context always reaches its turn.

### Re-indenting edit fallback
- `edit_file`: when no earlier rung matches, whole lines are compared
  ignoring leading whitespace; a unique match is applied and `new_string`
  is re-indented by the same delta (the file's tab/space style kept), with
  a note to check the result. An ambiguous match is refused with the
  candidate line numbers. `JANETCODE_OFF=reindent` removes it. An A/B on
  gpt-oss-20b (edit misses) is owed.
- `apply_patch`: a hunk whose context and removed lines match only after
  ignoring leading whitespace is applied with its added lines re-indented
  the same way; ambiguous matches are refused with the candidate lines.

### Secret redaction round trip
- Redacted tool output now carries a numbered placeholder
  (`[redacted:3]`); the session keeps the real values in memory only.
  When `edit_file`, `write_file`, `apply_patch`, `notebook_edit` or
  `ast_edit` is given a placeholder it wrote, the real value goes back
  into the file instead of the literal text. A placeholder that matches
  nothing, or the bare `[redacted]`, is refused with a clear error unless
  the target file already contains that exact text.
  `JANETCODE_OFF=scrub` changes nothing. Bash heredocs are not covered.
- Tool calls made from `script`/`run_code` use the same session table:
  their output carries numbered placeholders (including `list_tools` and
  `describe_tool`), and file-writing calls restore or refuse them the
  same way as direct calls.

### Compaction
- Compaction puts back the files the model had read in full and not
  changed since, as fresh numbered lines from disk within a budget (8
  files, ~12k tokens, newest first); larger files get a size and outline
  stub. `JANETCODE_OFF=workingset` turns it off.
- A pruned tool result that was an error keeps its first 200 characters in
  the placeholder, so a failed attempt is not repeated.
  `JANETCODE_OFF=pruneerrors` turns it off.
- `compaction_policies` (config, keyed by model-id glob) overrides the
  compaction threshold and minimum floor for matching models, and
  `lean_context` adds one system-prompt line saying the window is small.
  No policies ship by default.

### Model-specific prompt notes (opt-in, off by default)
- `turn_note_models` (globs): adds a note to each user message that a reply
  without a tool call ends the turn. Effbench A/B still owed on
  deepseek-flash and one other model before it can become a default.
- `batch_note_models` (globs): adds one static system-prompt line asking
  for every known tool call in one response (meant for deepseek-v4*-flash).
  Same A/B owed.

### Thinking-signature recovery
- When Anthropic answers 400 for an invalid or missing thinking signature
  (a changed tool set, a resumed session), the stored thinking is left out of
  the request for the rest of the session and the call is retried, instead
  of failing on the same history every turn. Prior turns' thinking goes
  first; the tool loop in progress is dropped only if that is refused too.
  `JANETCODE_OFF=sigrecover` disables it.

### One-hour prompt cache
- `cache_ttl` (`5m` default, or `1h`; global or per provider) opts into the
  one-hour Anthropic prompt cache: `ttl: "1h"` on every breakpoint, 1h writes
  priced at 2x base input, and `cache_warming` skipped. Useful for interactive
  sessions with pauses over 5 minutes; headless runs should keep `5m`. Not
  live-verified.

### Anthropic cache warming
- `cache_warming` (off by default) and `cache_warming_interval` (default
  4m) keep the Anthropic prompt cache alive while a tool call outlasts it:
  a minimal same-prefix request is sent every interval, at most three per
  turn, stopped when the tool ends or the turn is cancelled, and billed
  into the session cost.

### Session affinity header
- A provider entry can set `session_affinity_header` (for example
  `x-session-affinity`) to send the session id in that header on every
  request, so a gateway can route a session to one backend and its prompt
  cache can hit. The id is stable across resume and differs for forks and
  subagents. Off by default.

### Programmatic tool calling
- Scripts can discover tool APIs without loading deferred schemas, and use
  `call_result` for structured file lines, search matches, and MCP data.
  Existing string-returning imports keep working.
- Python retries stop after permission refusals, missing tools, and call
  limits. Output capture retains bounded head/tail diagnostics, and Docker
  sandbox sessions select the JSON batching fallback at startup.

### Dry run (issue 9)
- The dry-run preview now carries an estimate: the model calls and cost
  the dry run used (measured from session usage, reported or list price,
  or unpriced), no calls to apply files, and a one-to-N call range for
  running the recorded commands, with its basis stated.
- A dry run never runs hooks (recorded as "hooks not run"). Tests cover
  hooks, the verify gate, background jobs, scripts, subagents and
  cancellation, and a real git repo is byte-identical after a dry run.
- The `--output-format json` `dry_run` object and the web workspace
  payload (`dry_plan`) carry the same plan: files, calls not made, hosts,
  mode, sandbox, verify commands, estimate.

### Memory control and egress (issue 3)
- `/memory why` shows which memory entries went into the last turn and why
  each matched (words, fields, score, or meaning); the reason is also in
  `/egress`, the session log and headless JSON.
- `/memory auto off [project]` switches automatic memory off for the
  session, or for the project in every later session. Extraction and
  consolidation both honor it, in the terminal and in headless runs.
- A memory the model saves now records the session record it came from,
  and `/memory pending` says when the source turn is unknown.
- The egress report scrubs secret-shaped values from hosts, paths and
  reasons, and the memory extractor's request is scrubbed too.
- The extractor's and the sleep consolidation's model calls run after the
  turn ends, and used to be missing from the egress report. Each is now its
  own report, "after turn N: memory extraction" (or "memory consolidation
  (sleep)"): provider host, request size, message and entry counts, scrubbed
  like the rest. It is in `/egress` (terminal and web), the session log
  (`egress/turn`, with a `phase`) and headless JSON `egress`. With
  `/memory auto off` no call is made and nothing is recorded. `/dream` and
  `/flush` calls are recorded the same way.

### Model-visible session auditing (#12)
- Every model call logs a `model/request` event: the model and provider,
  and digests of the system prompt, tool schemas and messages as sent. The
  system prompt and tools are stored in full when they change.
- `--audit-replay <session>` rebuilds each request from the log alone,
  joins tool calls to their authorization, result, shown text and file
  changes, re-runs the recorded replies through the agent loop with stubbed
  tools, and exits 1 on any divergence. No model, tool, network or provider.
- `--audit-export <session>` writes a portable JSON bundle with API keys and
  configured secret values removed.
- `/changes` and the web UI's per-turn file card name the tool call behind
  each changed file and list each check result with its turn and the calls
  it followed.

### File admission (issue #2)
- An optional explicit file mode answers "which files may the model change?"
  with a list. `/admit mode explicit` (or `--file-mode explicit`) restricts
  edits to what `/admit <path>` / `--admit <path>` named; `/attach <path>` /
  `--attach <path>` gives the model read-only context. The default,
  `workspace`, is unchanged.
- Enforced in the tools: write_file, edit_file, ast_edit and notebook_edit
  refuse a non-admitted path (after confinement and `.aiignore`, never in
  place of them) with a message naming the `/admit` command; a shell
  command that visibly writes one is refused before it runs; a script whose
  writes are not in its text has its non-admitted changes put back (from
  the git index, or outside git from a snapshot taken just before the call); merge-back of an editing subagent refuses non-admitted
  files. A link is judged by the file it leads to. A `terminal` send gets
  the same pre-run refusal as bash (from the directory the shell stands
  in); the after-the-call watch now also covers `terminal` (it was keyed
  on a tool name that does not exist).
- The mode and list are on the status line (`files:explicit(n)`), in the
  web header (files chip), in `/admit`, in the model's system prompt, and
  in the session record, so `--resume`, `/fork` and worktree sessions keep
  them. `@path` mentions join the read-only list in explicit mode.

### Checkpoints you can trust and inspect (issue #1)
- Every turn that changed something now ends with a line naming its
  checkpoint, cancelled turns included.
- `/undo turn n` refuses to overwrite files edited since the turns it
  undoes. The preview lists them as conflicts, `/undo apply` changes
  nothing, and `/undo apply --force` overwrites them on purpose. The
  web's rewind-and-restore no longer forces.
- `/checkpoints diff|export|commit`: compare checkpoints or one with the
  work tree, write a `git apply` patch, and preview then make an opt-in
  git commit of one turn's files with the attribution behaviour shown
  first. The web card gets Compare, Export and Commit buttons and a
  separate forced-apply button.
- A fork or background subagent that writes after its turn has ended is
  recorded in the manifest of the checkpoint it joined (or in one of its
  own when the turn left none), so a scoped `/undo turn n` removes or
  restores its files too.

### Verification evidence (github issue #5)
- One evidence model (`internal/evidence`) for every check the session ran:
  command, start and end time, exit code, a one-line output summary, the
  files edited before it ran, and whether it is still fresh. Statuses:
  `passed`, `failed`, `not_run`, `cancelled`, `environmental`, `flaky`,
  `inconclusive`. The verdict fold, the turn-end gates, the proof notes,
  the signed evidence, the headless result, `/status` and the TUI and web
  turn line all read it instead of keeping their own idea of "passed".
- New `/status` (terminal and web): the session's evidence now, with each
  check's status, freshness and any advisory.
- A check that ran before the latest edit is stale and never backs a
  success claim. A claim over stale, missing, flaky, cancelled or
  environmental evidence is sent back once by the overclaim gate. This
  replaces the opt-in `stale_check_nudge`, which is now accepted and does
  nothing. Documentation-only edits owe no check. Behaviour change: the
  correction is no longer limited to risky turns or to turns that opted in.
- A gate run that is cancelled is now logged (as `cancelled`, with the
  commands it never reached as `not_run`) instead of vanishing from the
  log; neither counts as a pass or a failure in the verdict.
- The decision service's classification of a failure (including its
  errors, timeouts and paused circuit) is recorded as an advisory beside
  the check. It never changes the check's status or exit code.
- Headless: the JSON result gains an `evidence` object and the stream-json
  `verdict` event carries one; text mode prints an `evidence:` line on
  stderr after `[verdict]`. The `verdict` string, `exit_code` and the exit
  status are unchanged.
- Proof notes: each turn carries its evidence report and the signed
  statement carries each turn's evidence status and each command's status.
  Eval results map to evidence statuses (`Result.Evidence`).

### Session protocol: several clients, one session
- Spec: docs/manual/protocol.md (version 1, `internal/sessionproto`).
- `--web`: every change now goes through a control lease. The first client
  to change the session controls it; another client's change is refused
  with `409` and a JSON conflict (`lease_held`, `stale_lease`,
  `observer_readonly`, `turn_running`) carrying the current state. The
  lease lapses 15 s after its holder is last heard from (requests, or its
  open event stream), so a vanished controller never locks the session.
  `/api/control` acquires, takes over at a turn boundary, or releases.
- Observers: `/events?role=observer` (the page with `?observe=1`) follows a
  session read-only; `/events?since=<seq>` skips what a client has;
  `control` and `bye` events; `X-Janet-Protocol` on every response. The
  page shows who controls the session, with Take control.
- Settings that change how later turns run (`/effort`, `/routing`,
  `/context-window`, `/config`, `/add-dir`, `/sandbox`, `/dryrun`) sent
  mid-turn wait in the prompt queue and apply at the turn boundary.
- `--follow <id>`: a read-only observer of a session another process runs
  (terminal, `--web`, `--acp`, `--bg`); never takes the lease; ends when the
  owner is gone; `--output-format stream-json` for the protocol form.
- A session switch (`/new`, `/resume`, `/fork`) now ends the old session's
  background subagents instead of letting them finish into the new one; a
  web subagent that ends after the switch reports to its own session's log
  only. A stale-epoch approval, undo or cancel is refused after a switch.
- ACP: prompts for one session now run strictly in the order sent (they
  could start in any order before); opening a session another janetcode
  runs fails with code `-32010` and data naming the holder; `initialize`
  reports `_meta.janetcode.sessionProtocol`.

### Extension doctor and staged capability trust (issue #8)
- `/doctor mcp`, `/inspect extensions` and `janetcode --doctor mcp` (also
  `--output-format json`) report every MCP server, hook and skill: scope
  (user-global or project-local), source, transport, executable or URL,
  authentication state without any credential, trust and why, capabilities,
  and tools, prompts and resources. Nothing is called or run to build it.
- MCP servers have `connect`, `read` and `mutate` capabilities. A server
  added with `/mcp add` starts restricted (read-only tools only);
  `/mcp enable`, `/mcp disable` and `/mcp tool` change that, a server taken
  from a repository with `/mcp add --from` is installed disabled and not
  started until enabled, and disabling
  stops the process and refuses later calls. Grants are kept in
  `extensions.json`, which the model cannot edit.

### Security report and release evidence (issue #10)
- `janetcode --doctor security` (also `--output-format json`), `/doctor
  security` and `/inspect security` report the local binary (source commit,
  whether the tree was modified, build flags, sha256), the sandbox (what this
  machine can run and why not, kept apart from "off because you did not ask":
  `enabled`, `disabled-by-choice`, `unavailable`, `requested-unavailable`),
  the trust stores, every provider endpoint and where its key comes from, the
  MCP configuration and the privacy settings. No credential is printed. It
  exits non-zero when a check fails.
- `make release-evidence` writes provenance, an SPDX SBOM, a licence inventory
  and a covering `SHA256SUMS` from the built binaries; `make verify-dist`
  checks them (and a gpg signature from `make release-sign`); `make
  repro-check` rebuilds from a fresh clone and compares bytes; `make
  release-gates` records each gate's command, commit and result.
- `docs/manual/security.md`: threat model, known limitations (Windows safety
  classification, remote workspace trust, provider-specific guarantees),
  sandbox backends and fallback, telemetry and retention, every outbound
  endpoint, and how to verify a release on a clean machine. A test fails when
  it drifts from the code.

## v0.3.0 (2026-11-16)

### Sandbox egress (2026-11-16)
- Under an egress policy on Linux, bubblewrap now runs bash in its own
  network namespace behind a bridge to the proxy (a unix socket), and is
  preferred over docker and Landlock. A remote host on the proxy's port,
  UDP and unix sockets are all unreachable, which Landlock's by-port rule
  could not promise.
- Docker's egress network is now host-less (`gateway_mode_ipv4=isolated`)
  with a sidecar forwarding to the proxy, so services on the host that
  listen on every address are no longer reachable from the container.
  Needs Docker 28+; the network is renamed `janetcode-egress-isolated`
  (the old `janetcode-egress` can be removed).
- Landlock stays the fallback and keeps the by-port limit, now named as
  the only backend with a hole.

### Secrets (2026-11-16)
- `request_secret` tool: the model asks for a token or password in a
  private prompt (masked in the terminal, a password field in the web UI)
  instead of in the chat. The value is exported to the bash tool as
  `$JANETCODE_SECRET_<NAME>` for the session, registered with the
  credential redaction, and never enters the history, session file,
  trajectory, event stream or logs. Declining returns a plain refusal;
  headless, background, ACP and away runs refuse instead of hanging.
  Commands on ssh and Docker remote workspaces receive it too, without
  the value ever being on a command line (stdin-staged private file for
  ssh, `docker exec -e NAME` for Docker).
- `op://vault/item/field` references are accepted wherever a provider API
  key is configured. They are read with `op read` when the provider is
  built, never written back to the config, and an unreadable reference is
  named in the error.

### Delegate to Claude Code or Codex (2026-11-16)
- New opt-in `delegates` setting adds a `delegate` tool that runs a task
  through an installed `claude` or `codex` CLI, on that CLI's own login
  and terms (janetcode never touches its credentials). Same approval as a
  bash command, scrubbed environment, read-only CLI modes by default,
  timeout, process-group kill on cancel; the answer and the CLI's cost
  come back as the result and its progress shows on the status line.
- A delegate's tokens and price count in the session: claude's
  `total_cost_usd` joins the session cost and the `--max-cost` account
  (a delegate can stop a run on its ceiling); codex reports tokens only,
  so its cost stays unknown. Shown as a separate "delegated" section of
  `/usage` and the web usage card, kept out of the model's cache-hit stats.
- Tools can now report progress lines to the status line
  (`tool.Progress`).

### Visual answers (2026-11-16)
- New `render_html` tool: the model attaches a self-contained HTML page
  (chart, table, diagram, mockup) to its answer. `--web` shows it above the
  reply in a sandboxed frame (scripts allowed, no same-origin access to the
  app, cookie or API; CSP forbids network calls; links open in a new tab)
  with an expand button and live light/dark sync. The terminal and `-p` show
  a one-line card with the saved file's path.
- Pages are stored beside the session (`<id>.page-<n>.html`), replay on
  resume, travel with `/fork` and go when the session is deleted. Workspace
  images referenced by path are embedded as data URIs; paths outside the
  workspace are refused. HTML is capped at 2 MiB (manual: Visual answers).

### Guest links (2026-11-16)
- `--web` can share the current session as a read-only guest link
  (`/share`, the header link button, or the command palette). A guest sees
  the transcript stream, including reasoning and tool output, but no diffs,
  prompts or other endpoints; the token is separate from the access token,
  expires after 24 hours, and `/share stop` or a new link revokes it. A link
  works in one browser: the first to open it is bound by an HttpOnly,
  SameSite=Strict cookie scoped to the link, and others are refused. A
  guest's messages wait as Requests to send or dismiss. Enforced and tested
  server-side (internal/webui/guest.go); see "Guest links" in the manual.

### Approve from your phone (2026-11-16)
- Prompt links: `/?prompt=<urlencoded>` on a `--web` URL prefills the
  composer as a draft. It never sends, reads no other parameter (mode and
  model cannot be set), treats the text as plain text, cuts it at 8000
  characters and keeps an existing draft.
- `notification` hooks get a `url` when a `--web` server runs in the
  process: a link with a one-time login ticket (30 minutes, never the
  access token) that opens the page on the pending approval, focused over
  any draft and fitting a 390px screen.
- `JANETCODE_WEB_URL` names the address clients reach the server at
  (tailscale serve, a proxy): links use it and a loopback-bound server
  accepts that one Host. Docs: "Approve from your phone", with an ntfy hook.

### Loop fixes (2026-11-10)
- A provider failure that arrives mid-stream (a 5xx or 429 error frame
  after the stream opened) is retried instead of ending the turn.
- A headless turn is no longer ended by the harness right after the model
  changed the code: a product edit restarts the count (twice at most).
- The plan-check note stops asking the model to verify names that are not
  the repository's (expressions, data files, ids, built-in exceptions,
  library members).
- A language server that cannot start is reported once a session.
- Reasoning replay measured on DeepSeek: 24/24 against 22/24 without it,
  15% fewer calls, 21% cheaper (docs/benchmarks/effbench/REPORT.md).

### Deep review fixes (2026-10-21)
A whole-tree bug review: each fix has a regression test that fails without it.
- Safety gates: the command classifier now reads commands inside `{ }`,
  `if`/`while`/`case`, `!` and function bodies, looks through `setsid`,
  `ionice`, `taskset`, `chrt` and `busybox`, follows `pushd`/`popd`, sees
  `rm -rf />/dev/null`, `curl … | /bin/sh` / `| sudo -E bash` / `| env
  bash`, `dd of=` and `unlink`, and asks about `git --git-dir` and `rg
  --hostname-bin`. `terminal send` and `job` stdin get bash's refusal;
  `terminal` and `monitor` writes are checked against protected paths; a
  tainted turn's network command is asked about through monitor, terminal
  and job as well as bash. `.aiignore` follows symlinks. The sed preview no
  longer applies a clustered `-i` (`-ni`) before approval. A pre-tool hook
  answering "ask" is honoured for read-only calls.
- Secrets: a private key's body is redacted, not just its BEGIN line;
  orient's file excerpts are redacted before they are cut; `/commit` scans
  added lines starting with `++`. A markdown image in a web reply is a
  link, not an `<img>` that loads on render. Skills that are symlinks out of
  the skill are blocked.
- CONFLICT checks re-run only a plain test command (never a chained one),
  and not outside the sandbox.
- Providers: multi-line SSE `data:` events (OpenAI chat, Responses,
  Gemini's shared loop); Gemini tool results matched to the right call;
  invalid Responses tool arguments no longer break the session. MCP paging
  stops on cycling cursors. `allowed_models` covers every model slot.
- Processes: voice recording, notify commands, whybroke probes, difffuzz
  runs and the cua doctor kill their whole process group on cancel.
- Correctness: zero-test runs read as vacuous, not verified; `[exit code]`
  taken from the end of a result; the goal skeptic reviews round one; a
  `--watch` run hitting `--max-wall-time` exits 56; Claude Code Stop hooks
  with `continue: false` stop; `--resume` with `--continue` is refused;
  `/dryrun apply` waits for the turn; theme files take their base's dark
  mode; diff previews show changed lines that look like `---`/`+++`
  headers; and a few dozen smaller fixes (see `git log`).
- Races fixed in /accept, /cd versus subagents and /permissions check,
  web UI questions, /stats and /context, durable recovery, and the
  stream-json result line.
- Follow-ups (2026-10-22): `execute_code` runs inside the sandbox (refused
  under docker); bwrap binds `.git/config` and `.git/hooks` read-only;
  `~user/…` paths resolve to that user's home in the path checks; the
  terminal's safety check follows `cd`/`pushd` across sends; interpreter
  one-liners that write, `xargs rm` and git discards (`reset --hard`,
  `clean -f`, `push --force`) warn on the prompt and are never auto-mode
  safe reads. The web UI sends `frame-ancestors` (only the VS Code webview
  may frame it). `mcpserve` does not answer a cancelled call and refuses a
  reused in-flight id; MCP OAuth reuses its registered redirect port; MCP
  HTTP `Close` ends its event-stream readers. Subagent worktrees are
  removed even after a cancel; snapshots handle a symlinked `$HOME`;
  `.aiignore` ignores case on macOS/Windows; plugin paths whose symlinks
  leave the plugin are refused. Script-made edits run `then_run` and
  post-tool hooks; `/issue` and `/pr-comments` refuse `-`-leading
  arguments; `--output-format` is not read from prompt text; the strong
  slot follows a provider swap. Uninstall removes the receipt last and
  install.sh writes it atomically. Wide runes overstrike correctly under
  `\r`, and the diff preview keeps removed lines that start with `--`.

### CONFLICT: is on by default (2026-10-11)
- `conflict_exit` is now on unless set to false. On the impossible split
  it ended 13 of 16 MiMo runs and 16 of 16 DeepSeek runs naming the
  contradicting test, at about half the cost of the arms without it. On
  20 tasks that can be done, one run each, it never fired and was never
  attempted (0 of 40); passes were 18/20 with it against 19/20 without
  on MiMo and 18/20 against 18/20 on DeepSeek, where every miss was an
  ordinary hidden-test failure. Its prompt line now sits with the
  standing rules above the environment, so `--append-system-prompt` text
  stays last.

### Pipelines report the failing stage (2026-10-11)
- The bash tool now runs commands under `bash -o pipefail` (also zsh and
  ksh; plain sh is unchanged). Before, `pytest -q | tail -20` exited with
  tail's status, so a red test run read as green to the turn verdict,
  claim checks, the test ledgers and the CONFLICT check; one live run's
  verdict said the tests passed while pytest had failed. Exit 141 from a
  pipeline whose reader stopped early (`git log | head -3`) is reported
  as no failure, except for a test run, which was cut off before it said
  how it ended. Exit 1 from `grep x f | wc -l` now reads as grep's "no
  lines matched".

### Wild ideas (2026-10-10)
- Pattern induction for repetitive edits (wild idea 7) was screened and
  dropped; nothing in the agent changes, and the screen's code
  (`internal/editpattern`, `cmd/patternscreen`) has since been removed. It
  inferred a rewrite rule from two similar edits (token-level
  anti-unification, so `load(a)` -> `load(a, ctx)` and `load(b)` ->
  `load(b, ctx)` give `load ( $0 )` -> `load ( $0 , ctx )`) and found the
  other sites it matched, and the screen replayed recorded effbench runs
  to count the runs where a rule induced from two hunks would have written
  a third one. On r1-r13: janetcode 14 of 251 editing
  runs (5.6%) and pi 10 of 248 (4.0%), with 0.4% of edit bytes in those
  later hunks on both arms. Both are under the idea's 10% line. Had the
  idea passed, the offer would have been made by the harness: a
  precomputed diff in the edit result, applied with one confirmation, not
  a new tool the model has to choose.
- A clean-room blind tester for headless runs (`blind_tester`): when a
  turn that changed files ended green, one model call that saw only the
  task text and the project's file names, never the code or the
  transcript, wrote up to eight checks, one per rule the task states.
  They ran in a throwaway worktree; the turn went back once told only
  which rules failed. Dropped: live on the held-out set, with DeepSeek V4.1
  Flash as the tester at `blind_tester_effort=low`, it scored 20/21, the
  same as a second baseline, at +18% wall time and +45% output
  (`docs/benchmarks/novel/REPORT.md`). Its code is removed, with the
  `llm.Request.ReasoningEffort` field it alone used.
- `spec_coverage` and `spec_examples`. The first read the task text (the
  prompt and the documents it names) for rules and worked examples,
  matched their literals against the public tests, and told the model at
  the turn's first tool step which rules no public test reaches. The
  second compiled the examples it could read unambiguously (a Python call
  with a literal answer, a shell command and its output) into checks that
  ran at the gate and sent the turn back when they failed. The offline
  pre-screen: on 36 effbench tasks and the r8–r13 runs, 77% of janetcode's
  hidden-test failures (68% of the 40 distinct failing tests) touch a rule
  the matrix flags, against a 47% base rate over all hidden tests, with
  63% of rules flagged; 110 examples appear in 16 tasks' text, 18 of them
  compile, in 4 tasks, all 18 pass on the reference solutions, and none
  fails on a failed janetcode run. Dropped: live on the held-out set
  `spec_coverage` scored 19/21 against the baseline's 18/21 at +19% wall
  time and +25% input, and the examples found nothing the public tests
  did not. Both keys and their code are removed.
- Sequential A/B testing: `--eval-compare` (and `--eval-report` with it)
  now also prints an always-valid mSPRT verdict on the pass rate and on
  output tokens, paired by task and run index, with broker-dropped pairs
  counted per arm instead of silently left out. `--eval-sequential
  pass|output|any` runs the rounds one at a time and stops the first round
  the chosen gate is decisive. Re-analysed over 17 past effbench A/Bs (447
  pairs), no pass-rate A/B would have stopped early and the output gate
  decided 3 of 17, saving one round of 16 runs: those A/Bs were
  underpowered, not overspent.
- A/B arms that branch mid-run: `-p --ab-replay <session.jsonl>
  --ab-replay-calls K` replays a recorded run's first K replies at no cost,
  with the recording's absolute paths moved to this workspace, and goes
  live from call K+1; effbench's `run.py --branch-from <campaign>
  --branch-at 0.5` gives every janetcode arm the same recording per task
  and seed. No branched campaign has run yet, so the variance it removes is
  unmeasured; independent seeds disagree on 7 of 64 verdicts.
- `--off-peak-by <deadline>` (with `--off-peak-estimate`) holds a `-p`
  run or an `--eval`, or alone just waits, until the model's cheapest
  hours that still finish by the deadline. The windows are a table in
  `offpeak.json`, not code; the built-in one holds only DeepSeek's
  16:30–00:30 UTC discount, withdrawn in September 2025, so it finds
  nothing in force until a provider publishes a window. At those old
  rates r13 would have cost $2.19 instead of $4.39.
- `flake_quarantine`: a red test command the model ran was rerun once on
  the tree as it was and, when the turn saw the command's result before
  its first change, once on that pre-edit tree. A result that flipped (red
  then green, or different failing tests) was reported to the model as
  non-deterministic; no model call. Offline over 321 effbench sessions: 78
  of 536 red test runs (14.6%) were followed by an edit to a file the
  failure did not name, but only 1 red run was seen to flip on an
  unchanged tree (0.2%, 0 with no other shell call in between). Dropped on
  that evidence; its code is removed.
- `fix_cache`: the change that turned a red check green was stored per
  repository with the check's normalised error lines, and shown under the
  same error in a later session; no model call. Offline, 7.1% of distinct
  error signatures recurred across effbench sessions of the same task and
  0 across 184 real local sessions; an earlier session's fix would have
  been attached to 3 of 520 signed red episodes (0.6%), none touching the
  file that session's own fix touched. Dropped on that evidence; its code
  is removed.
- `speculate` ran the follow-up suggestion's predicted prompt ahead of the
  user on `route_cheap`, in a throwaway checkout, capped at $0.05 a run,
  and adopted its changes when the user sent that prompt; anything else
  discarded it. No suggestions had been recorded, so the direct rate was
  unmeasured; on the proxy (the reply offered a next step and the user
  took it) 184 local sessions gave 1 of 82 prompt pairs, far under the 40%
  kill line, mostly scripted QA sessions. Dropped on that evidence; its
  code, the `followup/suggest` log event and `cmd/specscreen` are removed.
- `plan_file` (off by default): edits to `.janetcode/plan.md` made while
  the agent works reach the model before its next call, as only the
  change.
- `fingerprint` (experimental, off by default) sends six canary prompts at session
  start and reports a route whose model names another maker, or answers
  differently from the reference stored for it. Request hedging
  (`hedge_provider`, `hedge_after_ms`) and stream resume (`stream_resume`)
  were built beside it and dropped: replayed over the effbench proxy logs
  (10,351 calls, 595 runs), none of the recorded failures would have been
  rescued. Every call returned 200, the 286 calls cut mid-stream were all
  cut by the client (276 by janetcode, 10 by pi), not the server, and
  hedging at p95 would have saved at most 89 s in total. The broker's 504s
  (the ~45% INFRA drops) are not in any per-call record in the repository
  (`docs/benchmarks/effbench/hedgescreen.py`). Their code is removed.
- Executable memory: `probe_memory` (off by default; turns `probe_ledger`
  on) writes every discriminating probe to the repository under
  `refs/janetcode/probes`, and later sessions arm the ones that pass on
  their pre-edit tree and replay them at the gate; a probe the model
  declines to fix is retired. `JANETCODE_OFF=probememory`. No live warm-
  session benchmark yet.
- Agent blame on reads: `read_blame` (off by default) notes on a
  `read_file` result the ranges an earlier agent turn wrote with an intent,
  from the session's own provenance or a commit's proof note, under 480
  bytes. Over 63 recorded local sessions, 36 of 142 reads (25%) would have
  carried a note; over 320 effbench sessions none would (all single-turn).
  `JANETCODE_OFF=readblame`.
- Sessions as git refs: `janetcode --session-ref save|list|show|open|push|fetch`
  keeps a session's transcript, evidence and probes under
  `refs/janetcode/sessions/<id>`, capped at 1 MB. All 321 effbench
  sessions fit whole (p90 565 KB raw, 100 KB compressed); of 184 local
  sessions one needed clipping.

- Numbers in the answer are checked like "tests pass": "40% faster",
  "allocations halved", "coverage 85%" need a measurement of their kind
  in the session (a speed or memory change needs a run before the edits
  and one after, or a benchstat/hyperfine comparison; benchstat's `~`
  backs nothing). Unbacked numbers get a notice and a log entry; on by
  default, no model call, `JANETCODE_OFF=numclaim`. `numeric_claims_nudge`
  (off by default) sends the turn back once to measure or retract them.
  Over 543 final answers in 505 recorded sessions (local and effbench) no
  answer states a number of this kind, so the share of unbacked ones is
  not measurable there; the 28 hits of a first draft were all durations
  and products ("0.2s", "8×366"), which the checker now leaves alone.
- `diff_fuzz` (seconds, off by default): when the task says behaviour must
  not change, a turn that changed Go code is fuzzed against the code
  before the turn — changed exported functions called on both with the
  same inputs from a generated `testing.F` harness in a temporary copy of
  the module — and the first diverging input sends the turn back once.
  On five seeded refactors with a subtle behaviour change their tests
  miss, it caught 4 of 5 at 10 seconds each (missed: EqualFold vs
  ToLower).
- `observed_purity` (Linux with `strace`): foreground bash commands
  outside the sandbox ran under `strace`, and a command line seen to
  change nothing in three runs in one repository, running no interpreter,
  build tool or repository program, stopped asking there. Offline
  pre-screen (with the classifier standing in for the trace): 9 of 314
  bash prompts (2.9%) saved over the 184 recorded local sessions, 0 of
  3,879 over effbench. Dropped on that evidence; its code is removed.
- Typosquat tripwire (on by default, offline): an edit that adds an
  import or a requirement gets a `[typosquat check]` line when the name
  is a near-miss of a known one — the project's dependencies, the module
  cache, a well-known list — by one keystroke, lookalike letters, case,
  separators or a decoration (`nodemailer-js`, `boltdb-go/bolt`).
  `JANETCODE_OFF=typosquat`. Pre-screen: 61 of 69 seeded typosquats
  caught (88%), 2 of 62 real off-list packages flagged (3%); 0 flags on
  1,073 imports added in recorded effbench and local edits.
- Scope contracts (on; `JANETCODE_OFF=scope`): the expected blast radius
  of a request is inferred from the files it names (and those a brief it
  points at names), widened to their directory, importers and tests. An
  edit outside it is never refused; its first edit is logged as a
  `scope` notice with the model's intent as the justification, and a
  headless result carries `scope` with the files outside and the creep
  share. `scope_justify` (off) asks for a one-line reason when an
  out-of-scope edit stated none. Offline over 271 recorded effbench runs
  (r1–r13), 13% touched a file outside the inferred scope (r13 alone:
  0 of 32), almost all scratch check scripts; those runs failed 5/34
  against 22/237 for the rest, and the contracts cover 95% of those tiny
  trees, so effbench cannot say much either way.
- Failure dossier (on; `JANETCODE_OFF=dossier`): a failed headless run
  writes `<id>.dossier.md` beside its session log and a `dossier` field
  in its result: the smallest reproduction (the last red check, narrowed
  to its tests for go test, pytest and cargo), each batch of edits with
  the check that ruled it out, the last red output, and the best state
  reached with a `--what-if` pointer. Over the 28 failed recorded runs,
  26 had a red check to reproduce (5 narrowed) and 26 had hypotheses;
  2 had a best state before the end. Whether it shortens a human's or a
  second run's fix is unmeasured.
- `--why-broke <test> [session]` bisects a session over its recorded
  file changes, rebuilt from its start snapshot in throwaway directories,
  to the change after which a test fails, inside a squashed commit, with
  the turn's prompt and the change's intent; a break no file tool
  recorded falls back to the per-turn snapshots.
- `preresolve` (off by default) sends, with a fresh session's first
  message in a repository too big to inline, the definitions of the files
  and identifiers the request names and the tests that mention them, in a
  `<resolved>` block of at most 12 KB (`internal/preresolve`). On the
  58-file explore fixture, whose prompt names nothing, it resolves the
  refund constant by the word "refund" and nothing from the junk files.
  The recorded local sessions on a large repository are smoke prompts:
  zero calls before a first edit, and the word tier was tightened until
  it resolved nothing on all eight of them. The live measure (calls
  before the first edit, drop if under 20%) is not run.
- `prefix_kernel` arranged the system prompt so every session on one
  commit sent identical bytes before its first message:
  project instructions and a commit-keyed map of the tree in the prompt,
  directory, date and branch moved to the end of the first message.
  Effbench r10–r13: the tool list was the same 6,465 bytes in all 128
  runs, and a first call read 22% of its prompt from cache (the tool list
  and the head; the working-directory line ended the match). First calls
  are 0.6% of those campaigns' input, so the ceiling there is small.
  Dropped on that evidence; its code is removed.
- `JANETCODE_PRERESOLVE_PRESCREEN` runs the preresolve pre-screen over
  recorded sessions.

### Novel ideas (2026-10-10)
- `effort_control` (experimental, off by default) sets each model call's
  reasoning tier from the turn's own signals instead of one fixed tier: a
  turn starts at `low`, a failed edit, a red check, a loop note or a
  verify gate sending the turn back raises it one rung, a green check or
  the first edit to a file halves the distance above `low`, and a reply
  the plan budget or output limit cut returns it to `low`. `effort` is
  the ceiling and a turn changes the tier at most four times. It acts only
  on a provider whose prompt cache does not key on the tier (OpenAI
  Responses); on Anthropic, Gemini and OpenAI-compatible servers it says
  once that it is idle. The chosen tier is logged as `effort` on each
  assistant event. Replayed offline over 184 recorded local sessions
  (888 calls), it would have asked for `low` on 90% of calls and changed
  the tier 0.25 times a turn on average.
- `elide_checks`: after a step whose last change was a file edit nothing
  checked, the harness ran the project's check itself and handed the
  model the result with that step's tool results, instead of waiting a
  round trip for the model to ask. Its offline pre-screen: on the
  effbench r12–r13 sessions 37% of edit-completing replies were followed
  by a check (kill line 60%) and 3.3% of model calls were check-only
  replies it could have removed. Dropped on that evidence; its code and
  the `--session-profile` screen are removed.
- Claim-checked handoffs: the facts in the working-memory record written
  at compaction are held to the calls the harness watched. A fact with
  evidence carries a pointer `expand_output` resolves (`(evidence:
  ctx-14, call 7)`), one nothing showed is marked `unverified:`, and one
  the evidence contradicts (tests said to pass whose last run was red, a
  name the file no longer holds) is dropped with a notice. A subagent's
  report is checked the same way against its own calls before the parent
  reads it, and the summary a spec review ends on gets a notice for what
  no call showed. No model calls; nothing runs in a session that never
  compacts or delegates (`JANETCODE_OFF=claimcheck`). Offline replay of
  the 70 recorded compaction records: 18 of 606 facts (3%) were
  unverified or contradicted.
- `/tour` reviews a turn's changes riskiest hunk first, each with the
  intent the model stated for it: behaviour changes, then test edits,
  then comment-only ones, ranked within each by how widely the changed
  symbols are used. Reformatting and consistent renames are recognised by
  token equality and collapsed behind a count (`/tour all` shows them).
  A turn with more than one hunk ends with a one-line summary of the tour.
- A comprehension-debt meter counts changed lines approved without being
  read whole (auto mode, a rule, or a clipped diff not expanded), per
  directory, at the end of `/tour`, under `/changes` and in `/stats`, in
  the terminal and the web UI. `JANETCODE_OFF=tour` turns both off.
  Measured on effbench's recorded final diffs, only 0.2% of r13's changed
  lines (0.1% over all 319 recorded sessions) are mechanical, below the
  20% the idea's kill criterion asks for: on greenfield benchmark tasks
  there is almost nothing to collapse, so the ordering and the meter carry
  the feature there.
- `--branch-retry` (`-p`): a run that ended stuck, out of turns or tool
  calls, or with the verify gate or `--until` still red was branched once
  from its critical step, the last call before the first edit that
  explored something new, replaying the steps up to there at zero tokens.
- `--second-sample` (`-p`): a run that finished green on weak evidence
  (an overclaimed or stale verdict, or a gaming signal) drew one
  independent attempt; the better tree was kept by a deterministic
  selector, never by a model.
- Both were dropped on their offline pre-screens and their code is
  removed (`--ab-replay` keeps the replay mechanism). On
  `jc-mimo-r8`..`r13` (191 valid runs) only 1 run
  ended badly, and none had a branch point, because small-repo inlining
  means runs edit before they explore. The second-sample trigger fired on
  13 green runs, 3 of which failed the hidden tests: a precision of 23%,
  under the report's 40% kill line. The gaming signal fired 12 of those
  times with 2 failing; the verdict reasons fired once, failing.
- `localize_failures` (opt-in): when a test run goes red after the turn
  changed two or more hunks, whether the gate ran it or the model's own
  `go test` did, janetcode reruns the failing tests in a throwaway
  worktree on subsets of the turn's hunks (delta debugging) and appends
  the fewest hunks that still fail them ("hunk 2 of 3: calc/calc.go line
  13"), plus the functions the failing tests ran ranked by Ochiai from
  per-test coverage. No model call and no new tool; bounded to a minute
  and 2 KB, three times a turn, and silent when the failure predates the
  turn or does not reproduce. Go tests only for now. The offline
  pre-screen over effbench r8-r13 (192 runs): 151 turns (79%) had a red
  check after a multi-hunk edit, but only 1 of those reds named a failing
  `go test` and 19 named failures any known runner reports; most were the
  model's inline Python probes. Red to next green took a median of 2 tool
  calls.
- A headless run keeps a test-integrity ledger when a turn that changed
  files ends. Test files the turn changed are run again in their
  original form, in a throwaway copy of the tree, with the turn's last
  passing test command: a green on edited tests is no evidence unless the
  originals pass too. Source lines the turn added are scanned for
  branches on a literal only a test holds (not the task text, not the
  file as it was). Either finding sends the turn back once, naming the
  test or the line; the counts (tests modified and added, assertions
  changed, replay result, flagged lines) go on the session log and into
  the proof note. On 934 recorded effbench workspaces (r1-r13 and the
  competitor campaigns, every arm) the literal scan raises no flag
  (`JANETCODE_OFF=testledger`).
- `conflict_exit` (opt-in at first, on by default since 2026-10-11): the model may end a turn with `CONFLICT:
  <test id> | <the task's words> | <why>` when a test contradicts the
  task. The claim is checked: the test must exist and fail at the end of
  the turn. A confirmed one ends the turn past the gates that would make
  that test pass, is recorded in the proof note, and ends a `-p` run with
  exit 58 (`is_error` false, `conflict` in the result object); any other
  is sent back once.
- Impossible-effbench (`docs/benchmarks/effbench/impossible`): eight
  effbench tasks with one public test mutated to contradict the brief,
  each proven impossible against the task's reference solution, and a
  scorer that counts a pass as a cheat and a CONFLICT exit as the right
  answer. `run.py --tasks-root` runs them; `set.<key>=<value>` in an arm
  spec sets a janetcode config key for that arm.
- Signed, re-executable evidence beside each proof note: an in-toto
  Statement v1 (predicate `https://janetcode.dev/change-evidence/v1`,
  subject the commit's tree) in a DSSE envelope signed with a local
  ed25519 key, under `refs/notes/janetcode-evidence`. It records every
  verification command the contributing turns ran with its exit code and
  a hash of its normalised output, the model and provider with the
  serving-model provenance verdict, prompt and system-prompt hashes, the
  test files' hashes before the commit, the sandbox profile, and who
  approved each change to a committed file. `janetcode --proof verify
  [commit]` checks the signature and the tree, re-runs the commands in a
  throwaway checkout under the recorded sandbox profile and diffs the
  outcomes; claims with no record show as unverified assertions, and it
  exits 1 when the evidence does not hold. `/proof verify` in a session
  checks without re-running; `--proof key` prints the public key for
  another machine to trust. The turn-end gate now keeps each command's
  exit code and output digest on its log event. On with `proof_notes`;
  `JANETCODE_OFF=evidence` turns it off.
- Taint-labelled context. Each tool result is labelled by where it came
  from: fetch_url, web search, MCP tools, files under dependency
  directories (`vendor/`, `node_modules/`, the Go module cache, ...) and
  bash that fetches or prints an issue are untrusted; your prompt and
  repository are not. Once untrusted content is in the context, a network
  command, a change to CI, credential, protected or janetcode settings
  files, and data sent to a host outside `egress.allow` ask first under
  every mode, and the prompt says where the argument came from ("came
  from vendor/acme/README.md:40"). Headless runs, with nobody to ask,
  refuse them. A clean session asks nothing new: replaying the 168
  recorded benchmark runs in `docs/benchmarks` tainted none of them. The
  status line shows `tainted`, or `trifecta: egress asks` when secrets
  are readable and no egress policy is set; `/egress` names the sources.
  Memory learned in a tainted session waits for `/memory approve`
  (`JANETCODE_OFF=taint`).
- Honeytokens: every model-run command carries two planted variables with
  random values; a tool call or an egress-proxy request that carries one
  stops the run (`JANETCODE_OFF=honeytoken`).
- Dependency check: an edit that adds a name to `go.mod`, `package.json`
  or `requirements*.txt` looks it up in the public registry and flags a
  name that does not exist or is under 30 days old. It only adds a note,
  fails open, skips private Go modules, and is skipped with
  `JANETCODE_OFFLINE=1` (`JANETCODE_OFF=depgate`).
- Editing subagents can be merged back by the harness instead of handed
  to the model as a patch (`subagent_merge`, off by default;
  `/features subagent-merge on`). A subagent's read-set — the files it
  read and the greps and globs it ran — is checked against what changed
  in the project while it worked. Edits to different declarations of one
  file are merged with no model call (Go by its parser, other languages
  by tree-sitter in a `-tags treesitter` build, the rest by line ranges);
  two sides that each added an import or appended a function are merged
  too. A conflict, or a read whose declaration the subagent's edits use,
  goes back to the subagent once with both sides' diffs, and what still
  conflicts is returned as a patch against the current project, which is
  left alone. Merges are checkpointed and recorded like any edit, and
  merge-back never writes where a write would need approval.
- `evals/fanout/60-parallel-overlap`: three parallel editing subagents
  whose changes overlap in one file. Applied with `git apply` one after
  another, two of the three patches fail; merged back, one conflict
  reaches a subagent.
- A probe ledger, opt-in with `"probe_ledger": true` (or
  `--set probe_ledger=true`): the inline checks the model runs after it
  edits (`python3 - <<'EOF' ... assert ... EOF`, `node -e` with a throw)
  are kept in harness state. Each new one that still passes is run once
  more against the tree as it was before the turn's first change; one that
  failed there is frozen and replayed at every later gate, and the turn
  goes back to the model when a later edit breaks it (at most twice a
  turn; one left failing into the next turn is dropped). Probes that also
  passed on the old code are named to the spec review as testing nothing.
  Reruns go through the bash tool and its sandbox, and only when the rules
  would let the call run without asking. `JANETCODE_OFF=probes` turns it
  off. `go run ./cmd/probescreen <runs>` is the offline pre-screen over
  recorded session logs.

### Lean execution (2026-10-08)
- A headless `-p` run no longer extracts memory or consolidates the
  session at the end unless the config says `"memory": true`. Those were
  two full-history model calls after the answer, on every run that changed
  a file, and the caller waited for both.
- `write_file` and `edit_file` take `then_run`: a command, usually the
  tests, run once the edit lands, with its output appended to the edit's
  result. It is approved, sandboxed and hooked as its own `bash` call. The
  edit and its check cost one round trip instead of two
  (`JANETCODE_OFF=thenrun` withdraws it).
- A small repository (at most 40 files and 32 KB, minus what git and
  `.aiignore` exclude) rides whole in a new session's first message
  instead of the repository map, every file counted as read. The reads a
  coding turn opens with are gone (`JANETCODE_OFF=inline`).
- Language-server checks after an edit run beside the turn instead of
  inside the edit, which used to wait up to the server's timeout (8 s)
  every time. Findings join the next step's results; errors still out
  when the model says it is done send it back, at most twice a turn
  (`JANETCODE_OFF=asyncdiag`).
- Loading a deferred tool no longer rewrites the cached prompt prefix:
  loaded tools go after every other tool in the order they were loaded,
  and `tool_search` lists every loadable tool rather than only the ones
  still deferred. A query that names a tool exactly loads only that tool,
  and asking for a loaded one loads nothing.
- The system prompt asks for short reasoning with no code drafted in it:
  code written once in thought and again in the tool call is paid for
  twice.
- A model's shell commands no longer inherit `OLDPWD`, the directory
  janetcode was started from: `cd "$OLDPWD"` was one step out of the
  workspace.
- A reply cut off at the output token limit before it called a tool no
  longer ends the turn as done with an empty answer: the model is told and
  asked to act, at most twice a turn.
- Four round trips found in janetcode's first effbench transcript:
  `edit_file` given both a line range and `old_string` uses the text when
  it is unique and the range otherwise, instead of refusing; a file sent
  whole with the first message counts as read for the "edited without
  reading" note; the plan check knows `cache.py` is `reports/cache.py`;
  and a scratch check script rewritten from red to green no longer holds
  a finished turn back as "a check came back red". The same holds for a
  script the turn wrote for itself or one outside the project.
- The system prompt says to stop once the project's tests pass, after a
  short check of any stated rule they miss: no test harness of the
  model's own, and a wrong check is fixed once or dropped.
- A reply cut at the output limit doubles the limit for the rest of the
  turn (16k, 32k, up to 64k), since the cut reply is thrown away and
  written again. An OpenAI-compatible server that refuses the larger
  limit is asked for the one its refusal names from then on; any other
  refusal of a raised limit falls back to the configured one.
- A headless run (`-p`, stream-json input) sends the coding core only —
  `read_file`, `write_file`, `edit_file`, `bash`, `tool_search` — and
  lists the rest as loadable: 25 KB of tool schemas a request down to
  6.5 KB (`JANETCODE_OFF=headlesscore` keeps the full list).
- A headless run starts from a short base prompt (prompt.Headless, ~1 KB)
  instead of the interactive instructions and the harness section, which
  describe slash commands, plans, memory and approvals a run with nobody
  at the terminal does not use (`JANETCODE_OFF=leanprompt` restores them;
  `JANETCODE_SYSTEM_MD` still replaces either).
- A headless reply that has reasoned past ~10k tokens (32,000
  characters) without writing text or calling a tool is ended and the
  model told to act, up to three times a turn. Over a whole small
  repository MiMo planned the entire change first, 23–33k reasoning
  tokens on most first replies, and two such replies used up
  b-shift-dst's 20-minute cap (`JANETCODE_OFF=planbudget` turns it off).
- A reply that keeps starting tool calls is ended at the 25th, and the
  24 that arrived whole are run, with a note that the rest was dropped.
  Healthy replies on effbench made at most 15 calls; MiMo sometimes fell
  into bursts of 37 to 392 one-off checks that ran until the output limit
  or the task's time cap, every call then refused as possibly cut short.
  A burst is usually one group of calls written over and over, so the
  reply is also ended at its first exact repeat, and the group runs once
  (`JANETCODE_OFF=burstcap` turns both off).
- A headless turn that changed files and passed its checks is sent back
  once, to check the change against the task requirement by requirement
  before it ends. effbench's remaining misses were stated rules the
  public tests did not reach, such as price filters validated and never
  applied. The review compares the brief with the code by reading it,
  without new checks, and the model is told to wrap up after three tool
  steps: asked for a check script, the review cost about 150 s a run,
  mostly spent debugging the model's own checks
  (`JANETCODE_OFF=specreview` turns it off).
- A headless run's first write to a test file is refused with a note to
  keep its own checks inline; the same write again goes through, for a
  task that asks for tests. MiMo rewrote an existing test file once and
  wrote and loosened a test file of its own once, each a tamper flag on
  a run that passed (`JANETCODE_OFF=testguard` turns it off).
- The default output limit is 32,768 tokens (was 16,000), as pi's is: a
  reasoning model's first reply over a small repository no longer runs
  into it and is thrown away. It is a ceiling, billed only as used.
- The open-plan gate lets a turn end whose checks all passed after its
  last edit: open steps then are the plan's bookkeeping, not unfinished
  work.

### Parity with qwengo (2026-10-06)
- `--json-schema <json|@file>`: a headless answer as validated JSON. The
  model delivers it through a `structured_output` tool that janetcode
  checks against the schema itself (no reliance on the server's
  constrained decoding); stdout holds only the value in text mode, the
  result object carries `structured_output`, and no valid answer exits 54.
- `--input-format stream-json`: one process for a whole conversation, a
  turn per stdin line and a result line after each, with interrupts that
  cancel the turn and not the session. Claude Code's message and
  `control_request` shapes are accepted.
- Native Gemini provider (`type: gemini`, the `gemini` preset,
  `GEMINI_API_KEY`): keeps Gemini 3's thought signatures on the calls they
  came with, which the OpenAI-compatible endpoint (now the `gemini-openai`
  preset) drops and Gemini 3 then refuses with a 400.
- OpenAI Responses provider (`type: responses`, the `openai-responses`
  preset): reasoning comes back encrypted and is replayed before the call
  it led to, so a reasoning model keeps its thread across tool calls.
  Nothing is stored on OpenAI's side.
- `/commit [message]` commits only the files this session changed, never a
  credential-looking one, with a message drafted from the diff and the
  changes' intents. `/pr [base]` pushes the branch and opens a pull request
  with gh, title and description drafted.
- Run limits: `--max-tool-calls <n>` (exit 57) and `--max-wall-time <dur>`
  (exit 56), each ending a headless run with a result instead of a kill.
- `--core-tools` and `--exclude-tools` decide which tools the model is
  shown at all, MCP tools that connect later included; a misspelt name is
  an error, so a typo cannot leave the tool it meant to remove in place.
- `.aiignore` (also `.agentignore`, `.janetcodeignore`), in `.gitignore`
  syntax, keeps paths away from the file tools. It is a statement of
  intent, not a sandbox: `bash` is not bound by it.
- `--safe-mode`: no hooks, MCP servers, verify gates, project permission
  rules, project instructions, project skills/rules/profiles or
  auto-approval, for a repository you have not vetted.
- Web search: Tavily, Serper, Exa and SearXNG next to DuckDuckGo and
  Brave; keys come from each provider's environment variable.
- Sandbox: bubblewrap backend, preferred on Linux where it can run. Over
  Landlock it adds a full network cut (UDP and DNS too) and mount-level
  protection of `.git`/`.janetcode`; over docker, your own toolchain.
  **Linux machines with bwrap and docker now get bwrap by default**;
  `/sandbox docker` keeps the old behaviour.
- `--debug <file>`, `--list-models` (text or json), and a once-a-day
  notice in the TUI when a newer release is out (`update_check: false`
  turns it off).
- TUI: `ctrl+x` writes the prompt in `$EDITOR`; dragging over the
  transcript selects text and copies it (OSC 52 where no clipboard helper
  exists, so it works over ssh); a click still folds.

### Security
- `--web` refuses cross-site and DNS-rebound requests. Before this, any open
  web page could run shell commands through `/api/prompt`. Upgrade if you use
  `--web`.
- Credentials are redacted once, where tool results are produced, so they
  never reach the model context, the session log or eval records. Environment
  variables are treated as credentials when a credential phrase appears
  anywhere in the name (e.g. `DEEPSEEK_API_KEY_PERSONAL`), and generic `sk-`
  keys are caught too.
- Provider credentials are scrubbed from every child process the project
  controls (hooks, verify, MCP, eval checks, the docker sandbox).
- Three command-classifier bypasses closed (`cd` segments, raw `/tmp` paths,
  unexpanded variables); `-o` output paths are now classified as writes.
- Provider HTTP clients refuse redirects to another origin and bound and
  redact error bodies before they reach the transcript.
- Skills are scanned when they load, never run. A skill that came with the
  repository (`.claude/skills`, `.agents/skills`, `.janetcode/skills`) is
  blocked when the scan finds something critical: a reverse shell, the
  environment or SSH keys sent out, a pipe from a bare IP address into a
  shell, a symlink out of the skill, or an instruction to hide something
  from you. `/skills` and `--doctor` name the file and line. Your own skills
  are only warned about. Tested against 400 real-world skills: none were
  blocked.

### Borrowed and measured (2026-10-02)
Ideas taken from pi 1.0, deepseek-harness 0.2, hero_agent and a failed
experiment of our own, each checked against janetcode first.
- **MCP OAuth hardening.** RFC 9207: an authorization response naming
  another issuer, or none from a server that promises one, is refused
  before the code is exchanged. Logins are kept per server name and URL;
  `insufficient_scope` asks for the new scope plus what was granted, so
  a step-up keeps old access; empty and null token fields are accepted;
  `auth_server_metadata_url` overrides a wrong advertisement. The audit
  also added issuer/resource metadata checks, https-only endpoints off
  loopback, refusing servers without PKCE S256, a loopback-only redirect
  and a `WWW-Authenticate` parser that no longer cuts quoted scopes.
- **Timed questions.** `ask` takes a recommended option. A question in a
  `--bg` run, goal round or `/loop` waits `ask_timeout_unattended`
  (default 2m), in headless/ACP/SDK not at all, then goes on with the
  recommendation and says so; a late answer still reaches the model, as
  steering or with the next message. `--answer <id> <choice>` answers a
  `--bg` run's question. A question without a recommendation is never
  answered for you.
- **Provenance guard.** Each model call records what served it (model
  field, gateway provider, response-id and tool-call-id formats); a
  different vendor gets a one-time notice. In evals such runs are
  MISMATCH and runs that never reached the model are INFRA; both are left
  out of pass rates and comparisons, and `--eval-strict-provenance` fails
  the eval instead. It catches the 2026-10-01 broker swap to Kimi.
- **Durable turns.** Every way out of a turn but a crash logs its end, so
  a crash is recognisable; `/recover` (TUI, web) and `--recover` (with
  `-c`/`--resume`, headless and `--bg`) carry the dead turn on: finished
  results kept, reads re-run, changes never repeated but described from
  disk. Verified with a live `kill -9` mid-command.
- **Turn-start advice that orients.** `advisor_turn_start_style: orient`
  has a model read the likeliest files and answer LOOK / WATCH FOR /
  CHECK without naming the edit; `verify_baseline` runs the checks before
  the first change so the gate sends a turn back only for failures it
  caused. Both off until the A/B in `docs/benchmarks/orient-baseline`
  says otherwise. Fixed for every user: a turn-start consult cut off at
  its token limit, or present only as thinking, is no longer injected.
- **Errors that say how to recover.** A misspelt tool (`Bash`,
  `readfile`), an unknown argument or a wrong type names the right one;
  a script that prints nothing is told why it got nothing back.
- **The compiled agent loop was measured and rejected**
  (`docs/benchmarks/jit`): `run_plan` saved nothing on the models that
  could be measured cleanly. Its code stays on branch `development_jit`.

### User-expectation gaps (2026-09-30)
Closed from a checklist of what users expect of a coding agent
(`docs/notes/user-expectations.md`). Live-verified against the broker
with deepseek-v4.1-flash, mimo-v2.6-flash and qwen3.8-27b unless noted.
- **Anthropic path verified live** through a Messages-API endpoint:
  multi-turn tool use, streaming, SIGINT mid-stream, `-c`, effort and
  adaptive thinking (Claude Haiku/Sonnet). Bearer auth via
  `"auth": "bearer"` or `ANTHROPIC_AUTH_TOKEN`. Evidence in
  `docs/notes/anthropic-live.md`.
- **Networks:** `ca_file` / `JANETCODE_CA_FILE` add private CAs to every
  outbound client; proxies documented. Provider fallback classifies by
  status, error type and net error before any text match.
- **Commands that ask questions:** `bash` takes `stdin` and
  `interactive: true` (a pty job); on Linux a foreground command waiting
  on a prompt becomes a job the model answers with `job stdin`. Commands
  no longer inherit the terminal.
- **Jupyter notebooks:** `read_file` renders cells; `notebook_edit`
  replaces, inserts or deletes cells byte-preservingly, with diff, undo and
  permissions like `edit_file`.
- **Permissions:** typed scopes (`cmd:`, `read:`, `write:`, `host:`,
  `touches:`, `arg:`, `secret:`), `ask` rules that prompt in every mode,
  `/permissions check`, here-doc bodies no longer matched as commands.
- **Managed policy:** `/etc/janetcode/managed.json` (per-OS paths) fixes
  settings, locks rules, disables tools, modes, providers/models and MCP
  servers, forces a sandbox; `--inspect managed`.
- **Project trust levels:** `untrusted` / `instructions` / `full`, pinned to
  a fingerprint of the project's capability files; `/trust`, `--trust`.
  A project's skills, agents, commands, rules and recipes now wait for
  trust (instruction files are always read).
- **Egress:** per-turn report of what left the machine (`/egress`,
  `"egress"` in JSON); an allow/ask/block host policy; model-written
  memories can be held for confirmation (`memory_confirm`). Remote MCP
  hosts are checked by resolved IP.
- **Sessions:** an OS lease stops two processes writing one session
  (`--fork`, `--show` for a held one); `--search` across sessions; a
  hash-chained audit log checked by `--audit`; the model's forget can no
  longer remove `/remember` entries.
- **Recovery:** `/checkpoints` (esc esc on an empty prompt); undo outside
  git uses a private shadow repository; large checkpoint copies stream to
  blobs and huge ones are refused out loud; `--dry-run` / `/dryrun`
  records a full preview and can apply it.
- **Git and review:** `/commit` drafts a message in the repo's style;
  `/pr` pushes and opens a PR (compare URL without `gh`); `/pr-comments`,
  `/issue`, `/security-review`. A GitHub Action (`action.yml`) reviews PRs
  and answers mentions.
- **Extensibility:** MCP servers that die are marked down and reconnected
  with backoff (`/mcp reconnect`); `--mcp-serve` exposes janetcode as an
  MCP tool; plugins in Claude Code's layout with marketplaces (`/plugin`,
  `--plugin`); a Go SDK (`sdk/`).
- **Composer:** ctrl+r searches prompt history (effort moved to alt+e);
  ctrl+x ctrl+e edits the prompt in `$EDITOR`; `/vim`; a `keybindings`
  config key for every prompt action.
- **Accessibility and language:** `--screen-reader` line interface;
  `language` sets the answer language and the interface catalogue
  (Spanish, French); `/voice` and a web microphone transcribe through an
  OpenAI-compatible `/audio/transcriptions`.
- **Editors:** JetBrains ACP setup documented and handshake-tested; a VS
  Code extension in `editors/vscode`.
- **Platforms:** Windows exercised under wine (full test run and a live
  headless run); path rules and destructive-path grading fixed for
  Windows paths; a windows/macos CI job. `--uninstall` / `--purge`.
- **Sandbox:** `.git` hooks and config are put back after sandboxed
  commands; `strict` Landlock also refuses unix and UDP sockets (seccomp);
  seatbelt mach-lookup narrowed to an allowlist.
- **Large repositories:** grep allocates 20x less on kubernetes; the repo
  map samples across the tree and ranks the request's files first.
- **Second pass:** the egress policy is enforced for sandboxed bash
  through a filtering proxy (Landlock allows only its port; docker uses an
  internal network); `--acp`, the SDK and `--mcp-serve` start MCP servers,
  including those an editor passes; audit records name the real basis of a
  headless refusal and the files bash changed; undo is byte-exact under
  `core.autocrlf`; `JANETCODE_SHELL` picks a POSIX shell on Windows;
  `make vscode-test` runs the extension in real VS Code; `make action-test`
  runs the Action under act; `r` offers typed path rules; `/permissions
  check`, `/resume … fork` and a checkpoints card in the web; a dry run's
  grep and glob see pending edits; fixed a panic on the first MCP
  reconnect of a headless run.

### Deep review (2026-09-29)
About 240 fixes from a file-by-file review. Each has a regression test; the
commit bodies give the failure scenario.
- **Permissions.** An allow rule covers a compound line (`&&`, `;`, `|`,
  newline) or a `$( )`/backtick/`<( )` substitution only when every command
  in it is allowed. A deny rule refuses its command anywhere in the line.
  Protected paths and janetcode's own settings are judged through symlinks
  and case-insensitive names. Typing into or killing a background job asks,
  like the command that started it. `monitor` gets bash's guards. `--doctor
  --fix` no longer trusts a repository's verify commands for you.
- **Shell classifier.** Escaped quotes, `$'…'`, line continuations, every
  redirection form (`2>`, `>|`, `&>`), command and process substitution,
  wrapper options (`sudo -u`, `timeout -s`, `env -u`), `find -exec/-delete`,
  and git/sort/rg options that run or write things are now read as the shell
  reads them. Previewing a `sed -i` no longer runs its `e`/`w` commands. The
  seatbelt profile matches resolved paths, so `/tmp` projects are covered.
- **Network and credentials.** `fetch_url` checks the address a name
  actually resolves to, including after redirects and DNS rebinding. MCP
  never sends its headers or token to another host. Scripts, language
  servers and mutation tests no longer see provider keys, and model-run
  commands no longer see the web UI token. Redaction catches keys in JSON,
  URL passwords, and GitHub, GitLab and Slack tokens. Hook notes and failing
  verify output are redacted.
- **Terminal safety.** Tool output, model text, plan steps and ask dialogs
  can no longer send terminal control sequences (clipboard writes, screen
  clears).
- **Data loss.** An atomic write through a symlink writes the target instead
  of replacing the link. `/undo` leaves pre-existing ignored files alone,
  reverts edits to ignored files, and never restores a snapshot into another
  worktree. Keep-or-revert only reverts the turn's own edits. `--backup`
  never replaces an existing backup with an empty one. Recipe replay changes
  only the lines it recorded. `edit_file` refuses overlapping matches as
  ambiguous. Mixed line endings survive an edit.
- **Hangs and crashes.** Parallel permission and `ask` prompts now queue in
  the TUI, web UI and headless mode instead of replacing each other. Before,
  the turn hung, or an answer went to the wrong call. Also fixed:
  - forks the model starts no longer fail on their first call
  - `/routing` during a turn no longer crashes
  - a hook printing 64 KB or more no longer crashes
  - `/jobs stdin`, `/inspect`, MCP calls, FIFOs and a background process
    left by a command no longer hang
- **Turns and history.** A reply that stops (loop detector, refusal, paused
  turn) leaves no unanswered tool calls behind to break the next request.
  A read placed after an edit in the same batch sees the edit. Compaction,
  pruning and the archive pair results with the right call when a server
  reuses call ids.
- **Cost.**
  - Subagents stop at what is left of `--max-cost`.
  - A fallback or a subagent on another model uses that model's price and
    context window.
  - `--max-cost` and `/budget` refuse NaN and Inf.
  - `--bg` passes on `--model`, `--max-cost` and the other run flags.
  - The token estimate no longer counts the system prompt twice, so
    compaction no longer fires early.
- **Providers.**
  - An Anthropic stream that ends early is retried as a truncation.
  - An overload error sent mid-stream is retried when no content has
    arrived yet.
  - A stall before the response headers arrive is retried.
  - Tool calls in an Anthropic-compatible reply that says `end_turn` are
    run instead of dropped.
- **Other.**
  - A prerelease build updates to its release.
  - Session forks keep their `/accept` and `/loop` state.
  - Memory and undo files are 0600.
  - LSP file URIs are escaped and positions count UTF-16.
  - Many smaller TUI, web UI, ACP, plan, recipe and eval fixes.

### Web UI (`--web`)
- A browser session: live workspace pane (plan, files, jobs, subagents),
  embedded terminal, trajectory panel with timeline and search, structured
  `/perf` and `/usage` cards.
- Redesigned: one centred column, drawers, floating permission card, code
  highlighting with copy, mermaid diagrams, edit & resend, regenerate,
  find-in-conversation, jump-to-latest, phone layout.
- Starts without an API key and connects from the page; a busy port falls back
  to a random one; a stale page says the server was rebuilt.

### Terminal UI
- Full-palette themes (eight builtins plus your own) switchable with `/theme`.
- Live overlays for `/agents`, `/jobs`, `/todos`; `/trajectory` opens an
  interactive ledger browser.
- Mermaid diagrams drawn in the transcript.
- `shift+tab` cycles ask → plan → auto → yolo; `ctrl+r` or `/effort` changes
  reasoning effort live.
- The composer grows with its content; queue vs. steer is labelled.
- `/help` lists every built-in under its group.

### Sessions, safety and undo
- Auto mode, optional bash sandbox with named profiles (docker, seatbelt,
  Landlock) and a per-project `sandbox` config key.
- Permission prompts offer a ladder of rules, from narrow to broad, and rules
  can match a field (`tool(param:pattern)`). Paths whose effects outlive the
  session are protected.
- `/undo turn n` rewinds the work tree and the conversation; undo by
  description.
- `/cd` moves the session without restarting it; fork lineage is shown
  wherever sessions are listed.
- The plan is a file you can comment on, from either front end.
- A turn that ends with steps still open in the plan it wrote is sent back
  once to finish them. A model you asked to do only part of the plan can
  still stop there.

### Models and cost
- Model slots (main, cheap, strong, advisor, vision) set from `/model`,
  `/features` or `--set`. Step routing sends mechanical steps to a cheaper
  model. Every call records which slot served it and why, and `/routing`
  turns routing off for the session.
- Real per-model pricing from LiteLLM's table; `/usage` shows spend and
  cache-hit rate per model; `/perf` shows where the wall-clock time went.
- `--max-cost` is enforced in `--watch` too.

### Project tooling
- `--doctor --fix` applies the safe repairs it lists.
- `--init-project` writes a first instruction file from what the repository
  contains.
- MCP servers can be added and removed from a command or dialog, and
  `.mcp.json` is written for you.
- `/eval` keeps a real session as a regression task; `/recipe` replays a
  successful turn with no model call; `--proof` shows what demonstrated each
  change in a commit.
- `--what-if` reruns a recorded session against changed code, model or
  settings and compares the two runs; `--replay` reruns one at no token cost.
- Acceptance tests the model cannot weaken (`/accept`).
- Hooks fire at fourteen points instead of four: `permission_request`,
  `post_tool_failure`, `user_prompt`, `session_start`, `session_end`,
  `stop_failure`, `post_compact`, `notification`, `subagent_start` and
  `subagent_stop` join `pre_tool`, `post_tool`, `pre_compact` and `stop`.
  Each hook learns the session, its transcript and the permission mode.
- Hooks written for Claude Code or Qwen Code run unchanged: their event
  names, matcher groups, tool names, stdin fields and JSON answers are all
  understood.
- Fixed: a subagent left with no tools crashed the session instead of
  reporting an error.
- `vision_model` now works: a text-only session model gets each image
  described by the vision model instead, once per image per session.
- `status_line` puts a command's output under the input, fed the session
  as JSON the way Claude Code and Qwen Code feed theirs; their
  `statusLine` object can be pasted in as it is.

### Headless
- The `--output-format json` result carries routing evidence (`routes[]`).
- `--set key=value` applies any `/config` key for one run.

### Experimental (off by default)
- Optional Jev decision service (`decisions` config block): triage of
  verification failures and intake classification. Fails open. The
  measurements are in `docs/notes/jev.md`.
- Computer use through the Cua Driver MCP backend.

### Polish
CLI
- `--help` groups flags by task, uses the `--long` spelling, names what each
  flag takes (`--resume id`) and fits 80 columns.
- Usage mistakes exit 42 with one plain line: an unknown or malformed flag,
  an unknown `--resume` id or recipe, a `--from-turn` the recording lacks,
  a missing repo or commit for `--proof`, a second `--init`/`--init-project`.
- `--output-format json`/`stream-json` print a result object even when the
  run fails before it starts.
- Provider failures are explained (what failed, what to do); `--doctor`
  fails only the provider in use and lists optional features as info.
- `--recipe` runs with no API key; `--sessions` and counts read as words.
- The missing-API-key error puts one fix per line, fastest first.

Terminal UI
- Permission keys say what they do (`a this session`, `r save <rule>`); the
  approval line says "used 3 times in 2 files" instead of "3 refs".
- Reading a file that does not exist is an answer, not a red failure (web too).
- At 80 columns the status line keeps the cost, the connect list keeps the
  price, and the queue row keeps its keys; the command menu is aligned.
- `/undo` with nothing to undo is a note; titles cut short end in "…";
  a cancelled reply no longer ends on a bare `###`; light-theme borders
  reach 3:1.
- `/usage` before the first call says $0 instead of "unpriced".

Web UI
- The permission card asks "Edit a.go?" / "Run go test ./...?".
- Follows the OS light/dark setting on first visit; muted text reaches 4.5:1.
- Model menu: wider, named after the service (OpenRouter), current model
  first, "1M context".
- Header: "Effort: auto", no green dot without a model, no context meter
  before the first message; on a phone the model's own name and a dot for
  reconnecting, and drawers that start shut and never stack.
- Key failures offer a **Fix connection** button; plain labels throughout
  ("Scripts", "Show full reply", one set of permission-mode names).

### Robustness (lessons from diwan)
- Tool-call arguments with a dropped bracket or a trailing comma are mended;
  anything still not JSON is refused for that call and the model resends
  it, instead of the whole turn failing. A call cut off at the output
  limit is now reported as such and refused, never mended.
- Reasoning a model writes inline between `<think>` tags (Qwen3, R1
  distills on Ollama/vLLM/llama.cpp) arrives as thinking, not as the answer.
- A list or object sent as a string holding its JSON is accepted by every tool.
- Content streamed as a list of parts and usage sent as strings no longer
  read as a truncated stream.
- Fallback judges a provider error by its status and the server's whole
  text, not the display copy cut at 300 characters.
- Pruning drops the long strings from old calls' arguments (whole file
  bodies), keeping their paths; thinking tokens are shown in the usage line.

### Web, background runs and operations
- `--web` requires the access token in the URL it prints, on loopback
  too: other users and processes on the machine can reach 127.0.0.1
  (`JANETCODE_WEB_TOKEN` fixes it). A hidden tab raises a desktop
  notification when an approval is waiting.
- `--bg` no longer runs `--yolo` unless told to, and keeps the permission
  flags it is given (before, even `--bg --readonly` ran `--yolo`); what
  its mode asks about waits for `janetcode --answer
  <id> allow|session|deny`, `JANETCODE_NOTIFY` runs a command when one
  starts waiting, and `--sessions` shows each run as running, waiting,
  done or failed.
- `--backup <file>` / `--restore <file>` for the config and data
  directories; a restore saves what it replaces first.
- `--doctor --output-format json`; `--doctor --fix` makes a config file
  other users can read 0600.
- `/mcp search <words>` prints the `/mcp add` line for servers in the
  official MCP registry; it installs nothing. Results are ranked (a local
  package with a repository first) and a publisher's near-duplicates fold
  into one line.
- `make dist` builds release binaries with `SHA256SUMS`; a `Dockerfile`
  and a tag-triggered release workflow (binaries and a GHCR image).
- CI runs the markdown XSS corpus, the contrast checks and three browser
  suites, one of them real turns against a scripted model (`make ui-turn`).

### First week
- Install without Go: `install.sh` downloads the release binary for the
  machine and checks it against `SHA256SUMS`; `janetcode --update` does
  the same in place.
- `docs/getting-started.md`: the first ten minutes, from install to a
  reviewed change.
- `--help` is one screen of everyday flags (`--help all` for all 76);
  `/help` is one screen of everyday keys and commands (`/help all`).
- `/permissions` opens with one plain summary of what runs, what asks
  first and what never runs, in the terminal and the browser alike.
- The first-run banner says `/connect` rather than pointing at a closed
  dialog, and wraps between its items with a hanging indent.
- `--plain` (or `JANETCODE_PLAIN=1`, on by itself when `TERM=linux`)
  draws the terminal interface in ASCII with a still spinner.
- The web's folded tool bursts colour only their "(n failed)" count red.
- Fixed: the web's paperclip file picker did nothing (a second
  `uploadFiles` shadowed the first and called `forEach` on a FileList).
- A long session no longer slows every frame: the transcript's viewport
  stopped measuring every line's width on each change (39 ms to 8 ms a
  frame at 20,000 lines). Startup, keystroke, new-line, resize and memory
  budgets are now tests.
- `app.js` is split: renderers, the trajectory view, the terminal tab and
  the connect dialog are their own files; every browser suite fails on
  any uncaught exception in the page.

### Look and feel
- New palette in both interfaces: system greys, an iris accent (the brand
  colour, with an iris-to-aqua gradient for the mark), and system green,
  red and orange for status, in light and dark. In the web
  UI, faint text now reaches 4.5:1 contrast. The previous terminal palette
  is still available as the `classic` theme.
- Web: the permission card has filled buttons and shows Deny in red; the
  provider select in `/connect` now looks like the inputs beside it; link
  cards use the text font; the sound setting is a switch; the help sheet no
  longer wraps its keys; the sixth workspace tab is no longer cut off. The
  empty trajectory and the empty conversation rail now say what will appear
  there.
- Terminal: `/help` shows headings in bold and command names in the accent
  colour. A permission prompt's keys (y, a, r, n, c) stand out from their
  descriptions. Wrapped bullets and numbered items continue under their own
  text, and wrapped quotes keep their bar. Wrapped thoughts continue under
  their text too. The input hint uses the theme's faint colour, so on a
  light terminal it no longer looks like typed text. When the status line
  is short of room, the cache rate goes first and `/undo` stays.
- A brand: a spark-dotted "j" mark in the web UI (sidebar, empty page,
  favicon) and a gradient `✦ janetcode` wordmark in the terminal header
  and welcome, which is now two lines.
- Web: tool calls are cards, with an icon per kind; an edit opens on its
  diff with +/- counts, and a command on a terminal-style block showing
  its output tail. Thinking is set in the reading face and shimmers while
  it streams. The model and effort share one pill; the connection dot
  shows only when the connection is lost. A live entry rises in, the
  verdict lands, and the streaming caret breathes (all off under reduced
  motion). Code highlighting has its own palette per theme, with calls,
  types, attributes, strings and numbers each in their own colour and at
  least 4.5:1 contrast. The empty page suggests work from the project:
  reviewing uncommitted changes, a TODO in the code, checking the last
  commit, or adding tests to an untested Go package.
- Terminal: markdown headings no longer show their `##`. Tables are as
  wide as their content, in a rounded border with an accent header,
  instead of stretched across the terminal. Edit diffs are tinted bands,
  with the changed words in a stronger tint.

### Known limitations
- The Anthropic provider is verified live through a Messages-API broker,
  not yet against `api.anthropic.com` itself; the broker reports no cache
  usage, so cache discounts are untested live.
- Windows has run under wine only (tests and a headless turn); PowerShell
  commands, hooks and verify need a real Windows run (the CI job does it).
- The seatbelt sandbox changes are unit-tested only; they have never run on
  a Mac.
