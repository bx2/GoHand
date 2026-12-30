# Check context compaction

The [test harness](../../compaction_live_test.go) checks whether an agent can combine a report, a correction and build output into one `write_json` call. Each fixture places the required values at different positions in tool output. The harness cuts the conversation at a turn boundary or inside a turn. It scores the proposed path and JSON without writing the file.

## Check fixtures and scoring offline

Run this command from the repository root:

```sh
go test ./internal/agent -run '^Test(Compaction(Pilot|Score|ScoreDuplicateKeys)|DropSemantics)$' -v
```

## Compare strategies with a live model

Both tests use ChatGPT plan quota. Sign in before running either command.

`TestLiveCompaction` compares the GoHand compactor, whole-history summaries, local trimming and intact history. `TestLiveDropArms` compares dropping all tool output, dropping only older output and summarizing older messages.

```sh
GOHAND_LIVE_COMPACTION=chatgpt go test ./internal/agent -run '^TestLiveCompaction$' -v -count=1 -timeout=20m
GOHAND_LIVE_COMPACTION=chatgpt go test ./internal/agent -run '^TestLiveDropArms$' -v -count=1 -timeout=20m
```

## Read saved trials

[Compaction trials](pilot.jsonl) and [drop trials](drop-pilot.jsonl) contain one JSON record per attempt. `pass` is the task outcome, not the Go test status. `calls` counts proposed calls; `usage.tool_calls` counts executions. `compact_ms` measures preparation, `usage.last_response.duration_ms` the resumed model request, and `total_ms` both. Usage totals include summaries. Costs are estimates, not plan charges.

The fixtures fit without compaction and don’t allow rereading archived outputs. The saved scores don’t include raw proposals, so you can’t recheck them for duplicate JSON keys.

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
