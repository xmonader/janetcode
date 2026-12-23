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
| `offpeak` | the built-in table | its only window was withdrawn in September 2025 |

Not run live: Jev and `effort_control` (no key here for either),
`escalate_after`, `delegates`.
