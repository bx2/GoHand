# Compare agent tools on historical GoHand tasks

The replay runs the current GoHand agent against the first parent of each fix in [the smaller tasks](tasks.json) or [the settings migration](settings.json). It reconstructs a conversation from the requirements and source excerpts listed in the fixture. It doesn't load your saved chats. Each trial gets a new directory without Git history, a copy of the same warmed Go build cache, and a new prompt cache key. The agents in a trial share the working directory and cache key.

## Inspect the saved pilot without using quota

Read the [interruption and private-reply pilot](ACTORS.md), [steering comparison](STEERING.md), [autonomous comparison](AUTONOMOUS.md) or [fixed-assignment pilot](PILOT.md). Recompute the tables from the saved measurements with Python 3.9 or later. Run these commands from the repository root:

```sh
python3 internal/agent/testdata/replay/actor_report.py
python3 internal/agent/testdata/replay/report.py internal/agent/testdata/replay/steering.jsonl
python3 internal/agent/testdata/replay/report.py internal/agent/testdata/replay/autonomous.jsonl
python3 internal/agent/testdata/replay/report.py internal/agent/testdata/replay/pilot.jsonl
```

For sessions with routing metadata, run the following command on the **root** journal. It already includes worker model calls. Don't add the same calls again from child logs.

```sh
python3 internal/agent/testdata/replay/actor_report.py --session /path/to/session.jsonl
```

The local viewer reads the journal without contacting the provider. It shows worker starts and finishes, job time after handoff, message routes, delays and model totals. `first` means the first assignment, `context` means insertion at a model boundary, `steer` means provider commitment, and `wait` or `stop` identifies a report consumed by that tool. An unmatched send has no recorded receipt. It may still be pending. Receipt does not prove that the model understood or acted on it. Summed model time can exceed wall time. Activity rows omit message bodies, but other rows in the same file can contain prompts and commands. Don't share the whole journal.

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

## Interrupt commands and compare private replies

Check the two historical fixtures without using quota:

```sh
GOHAND_ACTOR_STUDY=check go test -count=1 -timeout=5m -v -run '^TestActorStudy$' ./internal/agent
python3 -B -m unittest discover -s internal/agent/testdata/replay
```

**The following runs use ChatGPT quota.** Follow the [live pilot precautions](#run-the-live-pilot). Use new absolute paths. The two commands run eight and two trials respectively. The [study](ACTORS.md) links the exact revisions. Current code includes later fixes and added telemetry.

```sh
GOHAND_ACTOR_STUDY=chatgpt GOHAND_REPLAY_OUT="$PWD/actors.jsonl" \
  go test -count=1 -timeout=65m -v -run '^TestActorStudy$' ./internal/agent
GOHAND_ACTOR_STUDY=chatgpt GOHAND_ACTOR_VARIANT=lines GOHAND_REPLAY_OUT="$PWD/pair.jsonl" \
  go test -count=1 -timeout=24m -v -run '^TestActorStudy$' ./internal/agent
python3 internal/agent/testdata/replay/actor_report.py --coding actors.jsonl --pair pair.jsonl
```

The last command uses the saved peer and live-line records unless you supply `--peers` and `--lines`. To run just the separate, paid peer probe, use `GOHAND_PEER_STUDY=chatgpt GOHAND_REPLAY_OUT="$PWD/peer.jsonl" go test -count=1 -timeout=8m -v -run '^TestPeerStudy$' ./internal/agent`. The default compares steering, concurrency and queuing. Set `GOHAND_PEER_VARIANT` to `direct`, `addressed`, `settled` or `native` for other probes. The tested ChatGPT endpoint rejected `native`. The full-tool check uses `GOHAND_LIVE_LINE=chatgpt go test -count=1 -timeout=3m -v -run '^TestLivePrivateLine$' ./internal/agent` and prints timings to the test log.

## Compare steering on a larger feature

The `steering` study uses [one cross-package feature](settings.json) and four attempts in a seeded order. `single` has Bash and `parallel`. `unified` has those and all agent tools. They get identical requests. `suggested` and `required` add one sentence each to the last user message, not the system prompt. See the [exact wording and warm-up](../../replay_steering_test.go). No worker is started by the benchmark, even in `required`. A passing patch and compliance with the request to delegate are separate outcomes.

To check the larger fixture **without model calls**, run:

```sh
GOHAND_REPLAY=check GOHAND_REPLAY_EXPERIMENT=steering \
  go test -count=1 -timeout=5m -v -run '^TestReplayPreflight$' ./internal/agent
```

To repeat the live study, replace `autonomous` with `steering` in the [live pilot command](#run-the-live-pilot). This uses ChatGPT quota. Each attempt starts with a separate untimed model call using the same source history and cache key as the scored parent. The warm-up uses a different connection. Its output is discarded, and no requested tools run. Check the first scored call’s cache reads rather than assuming a hit. Each attempt has ten minutes for the whole team and 48 model steps per turn. Both the timer and token totals include workers through shutdown, not the warm-up or external grading.

The visible check runs the candidate’s `internal/config` tests. The hidden check runs the shipped configuration tests and [additional checks](settings_checks.go) through the public configuration and CLI entry points. They cover mixed files, updates, trust and MCP writes, `doctor` output and fallback, and the example and guides. The historical CLI test uses a private helper, so the additional checks call `cli.Run` instead of requiring a particular helper name. The score is not a full repository test.

The offline report counts actual worker starts, not just tool calls. It combines overlapping worker lifetimes before counting parent activity. Model time runs from a parent request to reported usage and includes network time. Shell time counts the parent’s `bash` and `parallel` tool intervals. Waiting counts explicit `wait_agent` intervals, not a parent using Bash to poll. Parent time after the last worker and worker time after the parent replies are shown separately. These are elapsed intervals, not measures of useful work. Run `python3 -B internal/agent/testdata/replay/test_report.py` to check the calculations.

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
