# Can an agent resume a task faster after compaction?

**Keeping recent messages intact led to two more correct edits, but no clear speedup.** GoHand produced the right edit in 4 of 8 attempts, versus 2 of 8 when summarizing everything. Only the two `mailer` attempts passed both ways. Including summary time, GoHand was 1.7 seconds faster on one and 4.0 seconds slower on the other.

**The missing details never reached the summarizer.** Keeping recent messages preserved the `export` delimiter in both attempts. Both summary strategies lost the older `indexer` and `reader` values. Trimming older tool output locally instead of summarizing kept the `reader` values and passed 6 of 8. Only the intact history retained the middle of the `indexer` report and passed all 8. Every failed attempt returned no edit.

On the four histories where GoHand and local trimming both passed, trimming saved a median **13.8 seconds** per pair, mostly by skipping summary generation. On the six where trimming and intact history both passed, trimming was faster four times and slower twice (median saving 0.38 seconds). Before changing defaults, test whether agents can recover omitted details by rereading archived outputs on longer tasks.

## Time and usage

These medians include **all eight responses per strategy**, not just correct edits. Times run through the first response after resuming, including preparation. GoHand took 16.6 s (11.8 s median preparation), whole-history summaries 16.2 s (12.5 s preparation), local trimming 3.9 s and intact history 4.6 s. The resumed request alone took 4.8, 3.5, 3.9 and 4.6 s respectively. Separate medians don't add up.

Median resumed input in that order was 14,301, 621, 14,365 and 19,506 tokens. Across the eight attempts per strategy, GoHand estimated $1.12, $0.35, $0.94 and $1.27 including summaries. These are estimates, not plan charges. The harness pins the pilot rates per million tokens: $8 input, $0.40 cached input, $10 cache writes and $40 output. No cached input tokens were reported in the 52 calls.

## What the pilot measured

On December 23, 2026, we ran four synthetic JSON migrations at two cut points each, once per strategy. Each attempt used `gpt-6.3-astra`, medium effort, standard speed, ChatGPT sign-in and a fresh cache key. The strategies ran sequentially in a different order for each task. Each strategy ran first once at each cut point.

The agent had to combine a legacy report with a later correction and new build output. It had one response to propose a `write_json` call. A pass required exactly one completed call with the right path and the entire expected JSON object, including types and array order. The harness didn't run commands, write the proposed file or allow rereading. A text response without an edit failed the task; it doesn't tell us which details the model remembered.

The original grader used the last value for duplicate JSON keys. Reruns reject duplicates in both the call arguments and the proposed file. The saved trials contain scores, not raw proposals, so we can’t check the original grades for duplicates.

`intact` replayed the full history. `whole` used GoHand's summary prompt on all messages. `gohand` ran the current compactor, keeping the most recent 20,000 **estimated** tokens unchanged. A cut at a user message (`turn`) needed one summary. A cut inside a turn (`split`) needed a second summary for the start of that turn. `trim` used the same cut but kept the first and last 1,000 characters of each long older tool result instead of calling a model. It left all other messages alone.

The cases deliberately stress truncation. GoHand sends only the first 2,000 characters of each tool result to the summarizer. `mailer` placed the legacy values at the start, `indexer` in the middle and `reader` at the end. `export` placed legacy values at the start but the new delimiter past the cutoff in a **recent** result. The offline test checks the actual summary input separately from the live scores.

These are four tasks, not eight independent examples of production work. All histories fit without compaction. They don't measure repeated compactions, warm caches, recovery by rereading, or work near the model limit. A separate probe of OpenAI's native compaction endpoint returned HTTP 401 before any scored trials. Neither summary strategy here used it.

## Reproduce the pilot

Run `go test ./internal/agent -run '^TestCompaction(Pilot|Score|ScoreDuplicateKeys)$' -v` to check the fixtures and grading offline.

The [live test](../../compaction_live_test.go) uses ChatGPT plan quota. Run it from the repository root after signing in:

```sh
GOHAND_LIVE_COMPACTION=chatgpt go test ./internal/agent -run '^TestLiveCompaction$' -v -count=1 -timeout=20m
```

[Saved trials](pilot.jsonl) are the `trial` JSON records in run order. `pass` is the task outcome, not the Go test status. `calls` counts proposed calls; `usage.tool_calls` counts executions, always zero. `compact_ms` measures preparation, `usage.last_response.duration_ms` the resumed model request, and `total_ms` both through the end of that response. Only the current GoHand path includes writing the compaction archive and checkpoint. Usage totals include summaries.

To check the counts and medians without using quota, run the following command. The cost total is `null` if any estimate for that strategy is missing:

```sh
jq -s '
  def median: sort | length as $n | (.[($n-1)/2|floor] + .[$n/2|floor])/2;
  group_by(.arm)[] | {arm:.[0].arm, n:length, correct:map(select(.pass))|length,
    compact_ms:map(.compact_ms)|median, resume_ms:map(.usage.last_response.duration_ms)|median,
    total_ms:map(.total_ms)|median, resume_input:map(.usage.last_response.input_tokens)|median,
    cost:(if all(.[]; .usage.cost_usd | type == "number") then map(.usage.cost_usd)|add else null end)}
' internal/agent/testdata/compaction/pilot.jsonl
```

## Would simply dropping old context work better?

A follow-up experiment dropped information instead of rewriting it, over the same four migrations, two cut points and ordering scheme (December 23, same model and settings). Three strategies, eight attempts each, recorded in [drop-pilot.jsonl](drop-pilot.jsonl):

| Strategy | Correct edits | Median total | Median resumed input | Est. cost | Model calls |
|---|---:|---:|---:|---:|---:|
| Drop everything (all tool outputs + images, any age) | 0/8 | 3.6 s | 397 tokens | $0.05 | 8 |
| Drop by age (everything outside the retained suffix) | 0/8 | 3.8 s | 14,015 tokens | $0.93 | 8 |
| Compact (`/compact`: summarize older messages, keep suffix) | 4/8 | 14.1 s | 14,288 tokens | $1.11 | 20 |

Both drop strategies failed every attempt: with the needed values absent from context, the model answered with text instead of proposing the required edit. Age-based dropping kept the fast path and cheap suffix-sized requests, yet still lost tasks whose only copy of a value sat in an older result — the `export` fix survived in the suffix, but its legacy inputs did not. Compaction reproduced the earlier pilot's 4/8, losing `indexer` and `reader` exactly where the summarizer's head-only clip removed the values. Compare the shipped `/trim` arm from the first pilot: 6/8 correct, no summary cost, and comparable resume latency.

Dropping replaced each old result's text with a fixed marker rather than deleting items, so call/result pairs stayed valid and the provider accepted the history. Images never appeared in these fixtures; their removal is verified only by the offline `TestDropSemantics`. These tasks deliberately depend on scattered historical details, which is the harshest realistic case for removal; tasks that tolerate forgetting would fair better, and nothing here measures recovery by rereading archived outputs.

Reproduce with `GOHAND_LIVE_COMPACTION=chatgpt go test ./internal/agent -run '^TestLiveDropArms$' -v -count=1 -timeout=20m` (skips without the opt-in).
