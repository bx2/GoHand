# Compare team memory and reflection

Read the [findings](RESULTS.md) and the study plans for [the initial pilot](PLAN.md), [recall](RECALL.md), [discovery](DISCOVERY.md), [project work](PROJECT.md), [coordination notes](LESSONS.md), [repair](REPAIR.md) and [repeated use](REPEAT.md). These are opt-in tests. They don't install a memory system or modify GoHand's normal prompts.

For the separate experiment where working sessions pick what to save and a dream maintains the shared store, see the [two-stage results](EPISODIC_RESULTS.md), [pilot plan](EPISODIC.md) and [update plan](EPISODIC_UPDATE.md).

## Check the two-stage experiment

From the repository root, run the report without inference. This is separate from `report.py --all`, which still covers the original seven studies.

```sh
d=internal/agent/testdata/memory
python3 -B "$d/episodic.py" --update "$d/update.jsonl"
python3 -B -m unittest discover -s "$d"
```

On macOS, check the exact inputs and the offline controls. This uses the prerequisites in [Verify the fixtures locally](#verify-the-fixtures-locally). The [grader](../../episodic_code_darwin_test.go) builds a known-good command and a stale-rule variant in separate sandboxes. It never runs the published model-written helper.

```sh
GOHAND_EPISODIC=check GOHAND_EPISODIC_UPDATE=check \
  go test -count=1 -timeout=5m -run '^Test(Episodic|EpisodeUpdate|SavedEpisodic)' ./internal/agent
```

The Go checks match the published artifacts, prompts, schedule, traces and Go fixture to the recorded hashes. For the original private run only, set `GOHAND_EPISODIC_VERIFY` to its absolute pilot directory to check the original conversation records too. A new run won't have identical artifacts. Use the Python reader to check a different run. It doesn't need the private histories.

## Check the saved measurements without inference

Use Python 3.9 or later. Run from the repository root:

```sh
d=internal/agent/testdata/memory
python3 -B "$d/report.py" --all
python3 -B "$d/handoffs.py"
python3 -B -m unittest discover -s "$d"
```

Without `--all`, the report reads only the original pilot. `--partial` validates completed rows in an unfinished run, not the missing attempts. It doesn't print a comparison table for an incomplete block. A stopped trial remains an attempt. The published project block contains one call-limit stop with passing patch tests and no completed reply. The validator checks the planned conditions, earlier-session references, restored snapshot hashes, prompt consistency, tool inventories, worker runs, paired receipts, grade summaries and per-call token totals. The separate handoff scorer compares the transcribed worker figures to the original traces. Neither script can reconstruct unrecorded text or candidate source patches from the metrics.

The report charges shared setup once to each strategy that uses it. Don't sum strategy totals. The combined physical usage counts each recorded session exactly once and already includes worker calls. A session can contain several model calls. All times exclude repository setup and external grading. Provider usage is not a subscription price.

## Verify the fixtures locally

Use a full Git checkout on macOS, the toolchain from `go.mod`, Git, Python 3, `/usr/bin/sandbox-exec` and an APFS temporary directory. Download Go modules first. The historical controls need the original commits and their parents locally. They don't need sign-in.

```sh
go mod download
GOHAND_MEMORY_STUDY=check GOHAND_MEMORY_PROJECT=check \
  GOHAND_MEMORY_LESSON=check GOHAND_MEMORY_REPAIR=check \
  go test -count=1 -v -timeout=5m -run '^Test(Memory|SavedMemory|RecallPlan|ProjectPlan|DiscoveryCue|RepeatAnswerKeys)' ./internal/agent
```

Expect the original CLI, defaults, fallback and migration checkouts to fail named tests that pass on the shipped revisions. The six original and two revised [scripts](artifacts/) are model output stored as text. The opt-in `TestMemoryScripts` and `TestMemoryRepairedScripts` check file hashes, then run them in disposable offline directories. Both use the two published [follow-up traces](../replay/pair.jsonl) and six other [actor traces](../replay/actors.jsonl), including four with no worker list. The repair check also includes the two original practice traces. Read the files before running them. The default tests don't execute these scripts.

## Run new trials

**These commands consume ChatGPT subscription quota and execute model-generated code.** Use a disposable macOS environment with GoHand already signed in to ChatGPT. The [study profile](local.sb) restricts shell writes to the temporary workspace and denies network access to the shell. The host model client is online. Historical preflight controls also use the existing [replay profile](../replay/local.sb) with local loopback. Neither profile is a VM. The toolchain and Go module cache are readable. The tests don't load personal chat history. Don't put untrusted or private files into the study inputs.

Use a new private destination for every run. The controller creates each output directory and refuses to overwrite an existing one. The plans, task requests and live gates are in [the main runner](../../memory_study_darwin_test.go), [tasks](../../memory_task_test.go), [recall](../../memory_recall_darwin_test.go), [discovery](../../memory_discovery_darwin_test.go) and [project](../../memory_project_darwin_test.go). Run the blocks serially to avoid competing for resources.

```sh
out=$(mktemp -d /tmp/gohand-study.XXXXXX)
d=internal/agent/testdata/memory
GOHAND_MEMORY_STUDY=chatgpt GOHAND_MEMORY_OUT="$out/pilot" \
  go test -count=1 -v -timeout=165m -run '^TestMemoryStudy$' ./internal/agent
python3 -B "$d/report.py" "$out/pilot/study.jsonl"
```

For a **new two-stage study** instead, use the same private `out` directory setup. The [pilot](../../episodic_darwin_test.go) selects the applicable plan based on which sessions leave files. The [separate update](../../episodic_update_darwin_test.go) starts from the reviewed, published shared memory, **not** your newly generated pilot. It stops early if there's no new episode. Inspect any generated text or code before reuse. These commands spend subscription quota.

```sh
GOHAND_EPISODIC=chatgpt GOHAND_MEMORY_OUT="$out/episodes" \
  go test -count=1 -v -timeout=165m -run '^TestEpisodicStudy$' ./internal/agent
python3 -B "$d/episodic.py" "$out/episodes/episodic.jsonl"
GOHAND_EPISODIC_UPDATE=chatgpt GOHAND_MEMORY_OUT="$out/update" \
  go test -count=1 -v -timeout=19m -run '^TestEpisodicUpdate$' ./internal/agent
python3 -B "$d/episodic.py" --update "$out/update/update.jsonl"
```

For the original seven studies, recall and discovery need the **local** pilot directory, not only the published JSONL. It contains the two practice histories per source and each dream's snapshot. `check` validates those local inputs without making new calls. Neither gets the evaluation answers or workspace of another trial. Discovery requires a short Markdown note for its inline treatment. Fresh dreams may not produce one. An unmet prerequisite stops the comparison; don't write a substitute note.

```sh
GOHAND_MEMORY_SOURCE="$out/pilot" GOHAND_MEMORY_RECALL=check GOHAND_MEMORY_DISCOVERY=check \
  go test -count=1 -run '^TestMemory(Recall|Discovery)$' ./internal/agent
GOHAND_MEMORY_SOURCE="$out/pilot" GOHAND_MEMORY_RECALL=chatgpt GOHAND_MEMORY_OUT="$out/follow" \
  go test -count=1 -v -timeout=90m -run '^TestMemoryRecall$' ./internal/agent
GOHAND_MEMORY_SOURCE="$out/pilot" GOHAND_MEMORY_DISCOVERY=chatgpt GOHAND_MEMORY_OUT="$out/show" \
  go test -count=1 -v -timeout=70m -run '^TestMemoryDiscovery$' ./internal/agent
```

The independent project study uses two earlier coding tasks instead of the trace audits. It doesn't require any other live block.

```sh
GOHAND_MEMORY_PROJECT=chatgpt GOHAND_MEMORY_OUT="$out/project" \
  go test -count=1 -v -timeout=105m -run '^TestMemoryProject$' ./internal/agent
python3 -B "$d/report.py" "$out/pilot/study.jsonl" \
  --recall "$out/follow/recall.jsonl" --discovery "$out/show/discovery.jsonl" \
  --project "$out/project/project.jsonl"
```

The lesson and repair tests start from the exact [reviewed pilot artifacts](artifacts/), not whatever a new pilot happens to produce. They run independently. The repeated-use test requires your own private practice sessions **and** the corresponding recall measurements. It rejects a mismatch before inference. The published recall metrics alone are not a replacement for the private history.

```sh
GOHAND_MEMORY_LESSON=chatgpt GOHAND_MEMORY_OUT="$out/lesson" \
  go test -count=1 -v -timeout=60m -run '^TestMemoryLesson$' ./internal/agent
GOHAND_MEMORY_REPAIR=chatgpt GOHAND_MEMORY_OUT="$out/repair" \
  go test -count=1 -v -timeout=85m -run '^TestMemoryRepair$' ./internal/agent
GOHAND_MEMORY_SOURCE="$out/pilot" GOHAND_MEMORY_RECALL_FILE="$out/follow/recall.jsonl" \
  GOHAND_MEMORY_REPEAT=chatgpt GOHAND_MEMORY_OUT="$out/repeat" \
  go test -count=1 -v -timeout=90m -run '^TestMemoryRepeat$' ./internal/agent
python3 -B "$d/report.py" "$out/pilot/study.jsonl" \
  --recall "$out/follow/recall.jsonl" --repeat "$out/repeat/repeat.jsonl"
python3 -B "$d/report.py" --lesson "$out/lesson/lesson.jsonl" --repair "$out/repair/repair.jsonl"
```

Use the published pilot to validate lesson and repair results, as in the final command. Don't combine those runs with a newly generated pilot when reporting physical usage. A seven-block report requires all sources to agree. Only start a live comparison after reviewing the memory files its agents could execute.

If a runner stops, inspect its log and keep any recorded failure. The runner writes a result before stopping on timeout. Check the last recorded case against the numbered log entries before using a narrower Go subtest selection in a **new** output directory. For example, `-run '^TestMemoryRecall$/^(isolation|run(2[3-9]|3[0-9]|4[0-2]))$'` selects only the remaining recall cases after case 22. Combine the measurement files in schedule order and validate them. Don't resume a block this way if it needs state produced by earlier cases in that block.

Keep the run directory private. It can contain model-generated commands, reports and files. Don't publish its contents directly. To prepare individual **measurement** files for inspection, run `python3 -B "$d/export.py" "$out/pilot/study.jsonl" "$out/study.jsonl"`. This removes absolute times, maps event IDs within each trial and rejects unexpected columns. Review exports manually before sharing. The audit notes and tools in `artifacts` were separately inspected; private conversation records aren't part of the export.
