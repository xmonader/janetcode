# FreeHand ideas: context meter and context_edit (2026-12-05)

Two ideas taken from microsoft/FreeHand (arXiv 2612.02442), whose authors
report that a harness giving the model a meter and control over its own
context beats first-party harnesses with frontier models, and loses to
them with mid-tier ones.

- **A:** defaults. **B:** `context_meter: true`. **C:** `context_meter`
  and `context_edit` both true.
- Build `77ba7e12`. Model `deepseek/deepseek-v4-flash` on OpenRouter.
- `--eval evals/hard` and `--eval evals/large`, 3 runs per task, 3 jobs.
- Context = input + cache read + cache write tokens over the run.

## Totals

| set | arm | passed | context | per solved | tool calls |
|---|---|---:|---:|---:|---:|
| hard | A | 18/18 | 545k | 30k | 92 |
| hard | B | 18/18 | 464k | 25k | 79 |
| hard | C | 18/18 | 712k | 39k | 103 |
| large | A | 14/15 | 1.9M | 138k | 289 |
| large | B | 14/15 | 1.1M | 79k | 183 |
| large | C | 14/15 | 792k | 56k | 171 |

Failures: 31-large-inventory once in A and once in B, 33-large-sum once in C.

## What this shows

**context_edit was never called**: 0 of 33 runs in arm C. With this model
and these tasks, which finish at 20k to 290k context with few steps, the
model does not choose to manage its context. Nothing here says whether the
tool helps; it says this model does not use it unprompted. That matches
FreeHand's own finding that the approach needs a frontier model.

Because the tool went unused, arm C is arm B plus one unused tool
schema, which makes it a second, independent run of the meter.

**The meter: a weak positive on `large`, nothing on `hard`.**
- On `large`, both meter arms read less context than the baseline: 42%
  less in B and 59% less in C, at the same pass rate, with fewer tool
  calls (289 down to 183 and 171).
- On `hard`, B read 15% less and C 31% more. The C excess is mostly one
  task (84-hard-re: 103k and 151k in two runs, against 22k to 65k elsewhere).

**The noise is the size of the effect.** Arms B and C differ only by an
unused tool, yet 35-large-deadcode used 157k to 168k context in B and
59k to 82k in C. The baseline itself spread from 59k to 261k on
32-large-rename. The repo's earlier session benchmark put run-to-run
spread at 21%. Three runs cannot separate a 40% effect from this. The
`--eval-compare` paired test reports no significant pass-rate change in
any pair. These files carry no paired context interval.

## Per-task context (tokens, three runs)

| task | A | B | C |
|---|---|---|---|
| 81-hard-unify | 35k 22k 37k | 30k 24k 36k | 24k 24k 33k |
| 82-hard-vclock | 21k 21k 22k | 22k 22k 21k | 23k 22k 22k |
| 83-hard-cents | 32k 39k 32k | 33k 33k 40k | 56k 35k 41k |
| 84-hard-re | 65k 22k 38k | 23k 22k 28k | 103k 151k 41k |
| 85-hard-topo | 51k 22k 22k | 22k 23k 23k | 24k 23k 23k |
| 86-hard-pn | 21k 21k 21k | 22k 22k 22k | 22k 23k 22k |
| 31-large-inventory | 33k 27k 37k | 24k 34k 34k | 36k 27k 41k |
| 32-large-rename | 261k 59k 207k | 96k 73k 46k | 77k 56k 38k |
| 33-large-sum | 22k 22k 41k | 21k 28k 31k | 41k 28k 37k |
| 34-large-headers | 240k 88k 281k | 79k 117k 52k | 61k 58k 76k |
| 35-large-deadcode | 167k 172k 288k | 156k 157k 168k | 82k 75k 59k |

## Next

- The meter is the candidate. Confirm on `large` with more runs (at least
  6 per arm) and a second model (zai `glm-5.3`) before turning it on by
  default.
- context_edit needs a model that will use it, or tasks long enough that
  the context fills (none of these come near a window). Until then it
  stays an opt-in experiment. An untested risk: Anthropic may reject a
  history whose earlier tool arguments were elided; only
  OpenAI-compatible endpoints were run here.
