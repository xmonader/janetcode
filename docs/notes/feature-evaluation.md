# Off-by-default features, run on real cases (2026-12-22 to 12-23)

What each feature did when it was run, as opposed to whether anyone had
turned it on. Live runs used `glm-5.3` on the Z.ai coding plan.

## read_blame

Four small Python modules, each with a real bug. A first session fixed and
committed it; a second, fresh one was asked to simplify the module and
drop special cases without a reason. The measure is whether the module
still passes a hidden check of the earlier fix.

| | without notes | with notes |
|---|---|---|
| batch 1 | 16 of 32 | 23 of 32 |
| batch 2 | 18 of 32 | 23 of 32 |
| both | 34 of 64 | 46 of 64 |

Fisher's exact test gives p = 0.12, 0.30 and 0.044. The second batch was
decided after seeing the first, so the last figure is optimistic. The note
appeared in 50 of the 64 runs that had it on, and nearly every run in both
arms also read the git history by itself. The notes were measured
with single-line changes included, which the feature left out until then:
three of the four fixes are one line long. One model, small modules, one
kind of request: it stays off by default.

Two earlier runs of this comparison were thrown away. In one the plan's
rate limit stopped 50 of 60 sessions; in the other the note never appeared,
because a small repository is inlined whole into the first message and the
model reads no file. The runs above have `JANETCODE_OFF=inline` in both
arms.

## localize_failures

Eight bugs: the model refactored four small Go packages, then one operator
in a changed line was flipped so that a test failed. A fresh session applied
the patch with `git apply` and had to get the tests passing. Three runs per
bug and arm.

| | off | on |
|---|---|---|
| repaired | 24 of 24 | 24 of 24 |
| sessions that got an answer | | 24 of 24 |
| median time | 103 s | 106 s |
| median output tokens | 7,362 | 6,973 |

Mean time was lower with it on four of the eight bugs and higher on the
other four. It helped most on the two slowest (342 s to 223 s, 235 s to
135 s) and hurt most on one of the quickest (67 s to 172 s); three runs a
bug do not settle either. No gain shown on small packages: off by default.

A first round of the same 48 sessions got an answer in 1 of 24, because
edits made by a shell command were not counted. The offline check, right in
65 of 65, had been handed complete edits and could not show it.

## outline_reads

Measured 2026-12-24 on the realrepo tasks (large Go repositories) through
`janetcode -p`, one run per task and arm, stopped at a cost limit. Tasks both
arms finished:

| model | tasks | passes off / on | input off / on | outlines sent |
|---|---|---|---|---|
| deepseek-v4.1-flash | 9 | 7 / 6 | 5.18M / 4.45M | 2 |
| inkling-2-small | 8 | 7 / 6 | 4.45M / 5.52M | 2 |

It stays off. It was used in 2 tasks of 9 on each model: they search first and
read a range, so there is seldom a whole-file read to answer. The differences
in the table are the noise of single runs, mostly from tasks where no outline
was sent. In 212 recorded sessions whole reads of long code files were about
29% of the tokens sent, but 64% of that came from one session. A fair test
needs tasks that make a model read whole files.

## The others

| feature | measured | result |
|---|---|---|
| `whybroke` | five recorded sessions it used to refuse | 25 of 25 right |
| `localize_failures`, offline | planted bugs, Python and Go | 26 of 26 and 39 of 39 |
| `diff_fuzz` | 52 commits of this repository | 11 or 12 have a function it can call; no false alarm on the refactors |
| `--session-ref save` | 77 recorded sessions | 76 whole, 1 clipped, 0 refused |
| `preresolve` | 45 commit messages, 35 session prompts | resolved something in 5 and 0 |
| `probe_memory` | four first sessions | kept a probe in 1: the others printed a result and asserted nothing |
| `fingerprint` | one session | took a reference; telling two models apart was not tried |
| `offpeak` | the built-in table | not measured live: its one window had ended, so it was removed; that DeepSeek had no window was wrong, and it was restored 2026-12-24 with the current one |

Not run live: Jev and `effort_control` (no key here for either),
`escalate_after`, `delegates`.

## 2026-12-26 -- leaving rarely used tools to tool_search (not shipped)

An interactive request carries 25 tools, 28 KB of schemas; `-p` carries 5.
Eight of the 25 (`symbols`, `render_html`, `request_secret`, `inspect`,
`cron`, `terminal`, `workflow`, `send_subagent_message`) were called in at
most 3 of 212 saved sessions and are 8 KB of that. They were deferred, named
in `tool_search`'s description, and six prompts that each want one of them
were run once a side on `deepseek-v4-flash` and `glm-5.3-flash`:

| wants | listed | deferred |
|---|---|---|
| `inspect` | 2/2 | 1/2; the other run edited files instead of answering |
| `terminal` | 2/2 | 0/2 |
| `render_html` | 2/2 | 1/2 |
| `workflow` | 2/2 | 0/2, `task` used instead |
| `request_secret` | 2/2 | 2/2 |
| `cron` | 1/2 | 2/2 |

One run a cell, so a direction and not a rate. A tool the model does not see
is mostly a tool it does not think of, and rare use is not a reason to hide
one: a user who wants it asks for it in words that do not name it. Hiding
only those that were found, or are of use only beside another tool, would
save under 1,000 tokens.

The same sessions held two archive lookups and no `expand_output` grep that
found nothing, so a ranked fallback for that was not built either.
