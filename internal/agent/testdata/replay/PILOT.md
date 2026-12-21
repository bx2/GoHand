# GoHand subagent pilot, December 21, 2026

**Keep fresh context as the default. Use a fork when the child needs earlier decisions.** Forked teams made the first edit sooner in this pilot, but neither team strategy improved the number of passing patches or beat the single agent's median elapsed time. The three tasks are too few to establish a general speed or quality ranking.

## Results

| Mode | Passing patches | Completed and passing | Median first edit | Median elapsed | Input tokens | Uncached input | Output tokens |
|---|---:|---:|---:|---:|---:|---:|---:|
| Single | 2/6 | 2/6 | 35.2 s | 108.2 s | 661,445 | 89,209 | 18,916 |
| Fresh | 2/6 | 2/6 | 23.6 s | 145.6 s | 1,012,644 | 193,410 | 26,215 |
| Fork | 2/6 | 1/6 | 17.4 s | 123.8 s | 1,315,246 | 168,353 | 25,021 |

Each row covers six attempts, including capped attempts. Token totals include the parent and children. All 334 recorded calls used `gpt-6.3-astra`, medium effort and standard service via ChatGPT sign-in. Usage is unavailable for any interrupted work without a completed call record. The provider didn't report a price.

We replayed [three historical tasks](tasks.json) twice in each mode. We reconstructed short histories from earlier requirements and pre-fix source, not original sessions. Every agent could edit files and use Bash and `parallel`. Teams always started two workers with the same briefs, then the parent reviewed their work. Each agent had 12 model steps and the entire attempt had 180 seconds. Single agents hit the step limit twice. Each team mode hit the time limit twice. This was not an equal-token comparison or a test of autonomous delegation.

## What the tests caught

All 18 patches passed their focused visible tests. Six also passed the held-back checks from the historical fixes. The hidden pass/fail outcome was the same before and after parent review in all 12 team runs. That does not mean the parent made no useful changes.

- **Timing label:** All six patches passed. In one fork run, both workers finished after about 21 seconds and the patch passed, but the parent returned no completed call before the deadline. The other fork run took 33 seconds. We count the timeout as a passing patch, not a completed success.
- **Ctrl-G paste expansion:** All six failed the historical terminal assertion waiting for the edited text to appear inline. The task asked to preserve the submitted edit and image, but didn't specify that exact display. In a separate diagnostic we replaced only that wait with a 300 ms delay. All six final patches passed the remaining draft and submission checks; the unmodified baseline failed and the shipped fix passed. This did not change the original scores.
- **Markdown table crash:** All six passed the width and four-column copy checks at 32–37 columns. All six missed the expected stacked layout at 23 columns.

In a separate package check, all 18 final candidates retained the original passing cases after excluding `TestShellAndPromptSettleSeparately` in the CLI package and `TestCLI/HeadlessTTY` in the command package. These failed on unchanged code in the replay environment. This was not a full-repository regression pass for each candidate.

## What the cache numbers mean

The harness used a new cache key for each attempt, shared within a team. It did **not** prewarm the parent history. Two of 12 forked children reported first-call cache reads (13,824 of 68,818 input tokens in total), versus zero of 12 fresh children. The parent ran later: all five fork reviewers with first-call usage reported a cache hit. Later calls within a conversation account for much of the overall cache reuse. The totals don't show how often a child would hit an already warm parent cache.

The next comparison should let the parent decide whether to delegate. Use tasks with independent work and decisions buried in longer, already cached histories. Specify the expected terminal behavior explicitly. Don't infer a P95 or change defaults from two repetitions per task.

[Reproduce the tables](README.md#inspect-the-saved-pilot-without-using-quota) from [the saved measurements](pilot.jsonl). The data omits prompts, commands, paths and original agent IDs. It retains call metrics and the start and end of each worker's lifetime. The separate post-run diagnostics above aren't part of the scoring harness.
