# Can the model recover missing details with session search?

**With search available, both reductions produced all eight correct edits.** Without it, trimming failed both `indexer` attempts and summarizing failed both `indexer` and both `reader` attempts. In all six corresponding search-enabled attempts, a search returned the missing legacy JSON and the edit passed. None of the six failures proposed an edit.

| Strategy | Correct | Used search | Median input tokens | Median output tokens | Median total time |
| --- | ---: | ---: | ---: | ---: | ---: |
| Intact | 8/8 | — | 31,577.5 | 68 | 3.70 s |
| Trim | 6/8 | — | 16,505 | 65 | 5.06 s |
| Trim + search | 8/8 | 2/8 | 16,694 | 68.5 | 3.94 s |
| Compact | 4/8 | — | 17,105.5 | 549.5 | 17.44 s |
| Compact + search | 8/8 | 7/8 | 32,750 | 563.5 | 21.19 s |

Across eight attempts, trim plus search used 184,849 input tokens (50,990 cached) versus 253,064 intact (none cached), 27% fewer in total. The median hides the extra rounds on the two recoveries. Compact plus search used 270,873 input tokens (131,075 cached). This small pilot supports trying local reductions before a paid summary, not a general speed or cost claim.

## What the pilot measures

On December 26, 2026 we repeated the [migration pilot](README.md) with six extra archived validation logs before each legacy report. The tasks, evidence placement and two cut points stayed the same. These are eight paired histories (four synthetic migrations, each cut twice), not independent samples of real projects. All histories fit intact.

We rotated strategy order across histories and ran one attempt at a time with `gpt-6.3-astra`, medium effort, standard speed, ChatGPT sign-in and a fresh cache key. `intact` kept all messages. `trim` used GoHand's local `/trim`. `compact` used `/compact`, including its separate summary for a split turn. Each reduction also ran with `+search`, which added the production `session_search` tool without telling the model to use it. The original messages and file reads were recorded in each trial's temporary session before timing began.

A pass required one complete `write_json` proposal with the correct path and exact JSON object, using the original strict grader. No file was written. Only rounds consisting entirely of search calls could precede the proposal, up to six searches in total. `searches` counts executions, not proposed edits. `legacy_hits` counts search calls returning the complete legacy JSON in a tool-result excerpt. That shows the evidence reached the model, not whether it used the evidence. No other tool could execute.

`total_ms` includes preparation and every model and search round through the final proposal or failure. `usage.input_tokens` and `usage.output_tokens` are cumulative across those same requests, including summaries. Repeated input counts again, even if cached. Medians include unsuccessful attempts. Don't compare timings directly with the earlier pilot, which had shorter inputs and no recovery rounds.

## Reproduce the comparison

Run `go test ./internal/agent -run '^Test(RecoveryHistory|CompactionPilot|CompactionScore.*)$'` to verify fixtures and grading offline. The following command **uses ChatGPT plan quota**:

```sh
GOHAND_LIVE_RECOVERY=chatgpt go test ./internal/agent -run '^TestLiveRecovery$' -v -count=1 -timeout=25m
```

[Saved trials](recovery.jsonl) contain the `trial` JSON in run order. To recalculate the results without making model requests:

```sh
jq -s '
  def median: sort | length as $n | (.[($n-1)/2|floor] + .[$n/2|floor])/2;
  group_by(.arm)[] | {arm:.[0].arm, n:length, correct:map(select(.pass))|length,
    searched:map(select(.searches>0))|length, with_legacy_hit:map(select(.legacy_hits>0))|length,
    input:map(.usage.input_tokens)|median, output:map(.usage.output_tokens)|median,
    total_ms:map(.total_ms)|median, model_calls:map(.usage.model_calls)|add}
' internal/agent/testdata/compaction/recovery.jsonl
```
