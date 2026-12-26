# Does masking older results save tokens after recovery?

**Keep trimming first.** Both strategies produced 8/8 correct edits. Across eight attempts, masking reduced input on the initial requests by 13%, but increased total input by 34%. Including searches, masking took 6.67 seconds at the median versus 3.88 seconds for trimming.

| Strategy | Initial input | All input | Cached input | Uncached input | Searches | Model calls |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Trim + search | 133,174 | 184,849 | 50,990 | 133,859 | 3 | 11 |
| Mask + search | 115,450 | 247,505 | 130,085 | 117,420 | 9 | 17 |

These are sums across each strategy's eight trials. Every masked attempt needed a search; only the two `indexer` attempts did after trimming. All ten attempts that used search received the legacy JSON in an excerpt. More input was cached during recovery with masking, so it used 12% fewer **uncached** input tokens. Cached tokens still count toward total input. Cache behavior and pricing affect the trade-off; more total input doesn't necessarily mean higher cost.

## What the pilot measures

On December 26, 2026, we reran the eight [longer migration histories](recovery.md), alternating which strategy went first. Each trial used the same `gpt-6.3-astra` settings, a fresh cache key, the same six-search budget and strict virtual-edit grader. Timings include preparation and all search rounds. The model had to recover information from old tool output in every masked case. These synthetic histories don't tell us how often real work needs that information.

The experimental policy automatically replaced the same seven long, older results that `/trim` shortened with `[Older tool output masked. Use session_search to recover details.]`. This tests **masking with a retrieval hint**, not masking alone. Both strategies kept the recent suffix, original history and call/result pairs. Neither ran a summary. The policy runs only in the pilot, not in ordinary sessions.

## Reproduce the comparison

Run `go test ./internal/agent -run '^Test(MaskingHistory|RecoveryHistory)$'` offline. For another live run, the following command **uses ChatGPT plan quota**:

```sh
GOHAND_LIVE_MASKING=chatgpt go test ./internal/agent -run '^TestLiveMasking$' -v -count=1 -timeout=15m
```

[Saved trials](masking.jsonl) contain the `trial` JSON in run order. To recalculate the totals without model requests:

```sh
jq -s '
  def median: sort | length as $n | (.[($n-1)/2|floor] + .[$n/2|floor])/2;
  group_by(.arm)[] | {arm:.[0].arm, n:length, correct:map(select(.pass))|length,
    initial:map(.first_input_tokens)|add, input:map(.usage.input_tokens)|add,
    cached:map(.usage.cached_tokens)|add, uncached:map(.usage.input_tokens-.usage.cached_tokens)|add,
    searches:map(.searches)|add, model_calls:map(.usage.model_calls)|add,
    total_ms:map(.total_ms)|median}
' internal/agent/testdata/compaction/masking.jsonl
```
