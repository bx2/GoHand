# Does a larger coding task need a delegation hint?

**Not in this replay.** With no hint, the model started two workers in 5.6 seconds and kept the core configuration migration for itself. Its patch passed in 269.5 seconds, 64.2 seconds sooner than the passing single-agent patch. The team used 58% more uncached input tokens and 29% more output tokens. This was one feature and one attempt per condition, not an estimate of the average benefit.

## What the model did

On December 21, 2026, we replayed [the settings migration](settings.json) from the first parent of [GoHand’s 17-file change](https://github.com/bx2/GoHand/pull/17). It required backward compatibility, locked updates from several entry points, offline diagnostics, regression tests, an example and two guides. The history included eight pre-change source and documentation files. A separate request primed each attempt’s cache. All four parents reused at least 94% of their first input.

The single and neutral requests were identical. Both used the same [replay prompt](../../replay_test.go) as the smaller autonomous study, not the interactive system prompt. Only the neutral parent had agent tools in this pair. The two other parents had those same tools and got [one extra sentence each](../../replay_steering_test.go): “For the main conversation only: consider using subagents if they would help.” or “For the main conversation only: use at least one subagent for part of this task.” The benchmark never started a worker, chose a context, assigned a role or required a review. All agents could edit the same checkout. Every parent had Bash and `parallel`.

| Condition | Workers | Passed | Elapsed | After last worker | Parent + worker calls | Uncached input | Output |
|---|---|---|---:|---:|---:|---:|---:|
| No agent tools | — | Yes | 333.7 s | — | 28 + 0 | 48,804 | 11,694 |
| Neutral (`unified`) | Fresh + fork | Yes | 269.5 s | 152.9 s | 25 + 22 | 77,228 | 15,070 |
| Suggested | Two fresh | Yes | 238.4 s | 115.2 s | 28 + 33 | 92,942 | 15,123 |
| Required | Two fresh | Yes | 307.7 s | 168.7 s | 32 + 31 | 98,490 | 16,058 |

Every tool-enabled parent chose the same broad split: one worker for instruction diagnostics, another for the example and guides. The parents handled the settings migration and integration. In the required run, the parent resumed the same documentation worker after its first reply. We counted that as one worker with two runs. Responsibilities come from inspecting the delegation messages during the trials; the saved records omit message bodies.

**No parent called `wait_agent`.** In the neutral run, at least one worker was live for 113.5 seconds. Parent model requests overlapped 101.9 seconds of that interval, and parent shell tools overlapped 11.3 seconds. The parent still spent 152.9 seconds after the last worker, including adding tests and checking the integration. That time is not a measurement of blocked waiting. None of the four attempts used `parallel`; worker concurrency happened through `spawn_agent`.

The neutral documentation worker inherited the history. Its first call reused 16,226 of 16,398 input tokens, leaving 172 uncached. Its fresh sibling started with only 885 input tokens, all uncached. This is one fork, not a basis for choosing a default. In the suggested run the fresh documentation worker asked for missing requirements and contacted its sibling about diagnostic output.

## What this establishes

The [smaller replay](AUTONOMOUS.md) saw no delegation in six opportunities. This neutral request showed that the model can delegate without encouragement. The feature had distinct deliverables, more context, a warmed cache and a larger time budget. These changed together, so we cannot identify a threshold or say which factor drove the decision. Suggesting delegation produced the shortest time here, but the neutral model made the same number of assignments. There is no replicated evidence that adding a policy would help.

All four attempts completed and passed both their own configuration tests and the held-back configuration, CLI and documentation checks. The unmodified checkout failed the held-back checks; the shipped fix passed. The score does not certify every requirement or a clean full-repository test run.

**Separate regression check.** After scoring, we ran the full Go suite in the [same sandbox](local.sb) on six checkouts: the original revision, the shipped fix and reconstructions of the four candidate patches from local snapshots. All six failed the same seven top-level tests across ACP, CLI, MCP and session. Each candidate retained all 404 passing baseline tests and subtests. We found no new failing test, but the suite was not green. The snapshots are not part of the saved records.

The attempts spent different amounts of time investigating test failures. In particular, the required parent spent 63.0 seconds in tools versus 22.7 seconds for the single parent. We kept that time in the results. The difference between elapsed times cannot be attributed entirely to delegation.

## Reproduction

[Generate the comparison locally](README.md#inspect-the-saved-pilot-without-using-quota) from [four anonymized records](steering.jsonl). The seeded order was suggested, single, neutral, required. All 199 scored calls used `gpt-6.3-astra`, medium effort, standard speed and ChatGPT sign-in. They recorded 5,158,748 input tokens (4,841,284 cached) and 57,945 output tokens. Four separate warm-up calls used 62,231 input and 20 output tokens. No dollar price was reported. See [the grading and timing rules](README.md#compare-steering-on-a-larger-feature) before running the live test.
