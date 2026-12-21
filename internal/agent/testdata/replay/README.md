# Compare agent tools on historical GoHand tasks

The replay runs the current GoHand agent against the parent of each fix in [tasks.json](tasks.json). It uses the requirements and source excerpts named in that file to reconstruct a short conversation. It doesn't load your saved chats. Each trial gets a new directory without Git history, a copy of the same warmed Go build cache, and a new prompt cache key. The agents in a trial share the working directory and cache key.

## Inspect the saved pilot without using quota

Read the [autonomous comparison](AUTONOMOUS.md) or [fixed-assignment pilot](PILOT.md). Regenerate either report from the repository root with Python 3.9 or later:

```sh
python3 internal/agent/testdata/replay/report.py internal/agent/testdata/replay/autonomous.jsonl
python3 internal/agent/testdata/replay/report.py internal/agent/testdata/replay/pilot.jsonl
```

## Check the fixtures locally

Use a full Git checkout on macOS with the Go toolchain from `go.mod`, Git, `rg`, Python 3.9 or later, `sandbox-exec`, and an APFS temporary directory. Run these commands from the repository root:

```sh
go mod download
GOHAND_REPLAY=check go test -v -count=1 -timeout=8m -run '^TestReplayPreflight$' ./internal/agent
```

Expect `original fails, reference passes` for each task. The controls verify that a named test fails on the original code and the selected checks pass on the shipped fix. A build failure or a missing test isn't an acceptable negative control. The historical terminal fixture gets its own `TMPDIR` so its external editor can write the draft.

## Run the live pilot

**This uses your ChatGPT quota and executes model-generated commands.** Sign in to GoHand with ChatGPT first. Use a disposable development environment. The [macOS profile](local.sb) limits writes to the temporary workspace and permits loopback for local test servers. It is not a VM: commands can read the Go module cache and use local services. These limits apply only to the replay, not to normal subagents.

```sh
GOHAND_REPLAY=chatgpt GOHAND_REPLAY_EXPERIMENT=autonomous GOHAND_REPLAY_OUT="$PWD/results.jsonl" \
  go test -count=1 -timeout=80m -v -run '^TestReplayAgents$' ./internal/agent
python3 internal/agent/testdata/replay/report.py results.jsonl
```

Choose a new absolute output path for each run. The runner repeats the local controls, then writes one JSON line per completed attempt. It keeps earlier results if interrupted. Ordinary `go test ./...` uses a simulated provider and skips live and platform-specific checks.

## Compare autonomous choices

The autonomous pilot has six matched pairs: three tasks, each repeated twice. Seed 42 shuffles the task blocks. Each arm goes first once per task. Both get the same system prompt, history, request and any additional `criteria` from the fixture. The extra criteria make the Ctrl-G display and 23-column table requirements explicit. The tests are unchanged.

`single` offers Bash and `parallel`. `unified` adds the session-scoped agent tools with both fresh and forked contexts. No instruction mentions delegation or review. Both arms use medium reasoning effort and standard speed, with a five-minute deadline and 24 model steps per turn. Workers can choose their own tools, and the parent can override worker models and effort. The report counts actual worker starts, not just tool availability or attempted calls.

The runner records the parent return time separately from the time all workers have stopped. It waits for the files to settle before grading, not before the parent replies. It never requests an extra review. A worker that finishes later counts toward elapsed time and usage. The saved parent tool events include tool names and timestamps, not arguments.

## Reproduce the fixed assignments

Set `GOHAND_REPLAY_EXPERIMENT=fixed` instead, or omit the variable, to use the original prompts without the added criteria. The fixed pilot has 18 attempts: three tasks, three modes, two repetitions. The task blocks and mode order use seed 42. Each mode occupies each position twice. The model uses medium effort and standard speed. Each attempt has three minutes for the whole team and up to 12 model steps per turn. Equal time does **not** mean equal tokens or model calls.

- **Single**: the parent implements the entire request using Bash and `parallel`.
- **Fresh**: two workers get separate briefs, one for production code and one for tests or documentation. They start together. The parent reviews their shared edits and reports afterward.
- **Fork**: workers get the same briefs and also start with the reconstructed history. The runner doesn't warm this history with a parent model request. A hit on a child's first call can reflect sibling reuse, not necessarily a previous parent call.

The fixed experiment measures the cost of using a team even when delegation might not help. It does not measure a model's ability to decide when to delegate.

## Read the grades

**Success** requires the parent to finish within the limits and both focused test sets to pass. Visible checks use the candidate's tests. Hidden checks replace the selected package's tests with the original fix's tests, require the named cases to pass, and check the guide where specified. In the fixed experiment, the workers column grades the files just before parent review against those same hidden checks. The model never sees the held-back results. A passing patch at timeout is not a completed run.

Elapsed time includes delegation, editing, verification by the agents, and review. It excludes setup and external grading. First edit is the first detected Go or Markdown file modification, sampled every 150 ms. It may be a test edit. Token counts sum provider-reported calls, not unique context or bytes transmitted. Interrupted work without a usage record is missing from those totals. A dash in the cost column means no price was available or no attempt succeeded. Compare matched task/repetition blocks; don't infer a tail latency or a population win rate from this pilot.

## Check the live worker protocol separately

This opt-in test uses ChatGPT quota and executes commands in a disposable macOS workspace. It explicitly requests a worker, so it is **not** a benchmark attempt. The test controller releases a blocked command only after the parent replies, then verifies a follow-up to the same worker.

```sh
GOHAND_LIVE_WORKER=chatgpt go test -count=1 -timeout=4m -v -run '^TestLiveSessionWorker$' ./internal/agent
```
