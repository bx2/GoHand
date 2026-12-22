# Can agents build shared memory from their own notes?

**Yes, but the first bottleneck was what the working agent chose to save.** In a [33-session pilot](EPISODIC.md), one of four agents with a private folder wrote a note. The notes-only dream therefore saw just one side of the team's conventions. Readers did worse than those given the same sessions' original records. In a separate [four-session update](EPISODIC_UPDATE.md), an agent saved a correction and a second dream merged it with the existing shared memory. A fresh reader got **5/5** fields right versus **2/5** with the old memory.

This is evidence that the two stages can work, not that scheduled dreaming is better than direct access to relevant history. These are isolated experiments. The GoHand application doesn't run them on your conversations.

## What the working agents saved

Two independent sessions each knew part of the task. A knew five worker and timing definitions. B knew the other four: handoffs, messages, worker input and acknowledgment latency. Both answered their own questions exactly in all three conditions. Each received the reference values for its part after submitting its answer. The agent could write at any time using Bash; no turn was added to ask for notes. See the [exact cues](EPISODIC.md#freeze-the-comparison-before-inference).

| Working sessions A and B | Saved before feedback | Saved by end | Seconds including feedback | Uncached input | Output |
|---|---:|---:|---:|---:|---:|
| Bare agent | No folder | No folder | 34.114 | 8,088 | 723 |
| Offered an episode folder | 0/2 | 0/2 | 35.561 | 8,669 | 754 |
| Asked to save when useful, free to save nothing | 0/2 | 1/2 | 41.345 | 10,416 | 966 |

B wrote a [500-byte note](episodic/practiceB-solo-judgment.trace-audit.md.txt) after favorable grading feedback in the last condition. That feedback turn took 8.234 seconds and two calls, versus 2.126 seconds and one call in bare B. The total difference between working sessions isn't a direct measurement of writing cost. Both requests and model behavior varied across conditions.

Neither agent in the offer-only pair left a file. The planned empty-folder control represents that outcome. There was no dream from an empty input, no hidden transcript fallback and no replacement attempt. The only notes-only dream in this pilot therefore **rewrote one note**, rather than merging two. All input, output and evaluation directories were separate. Later sessions saw the assigned files only if they chose to look. Access times changed in all 18 evaluations with files. That doesn't establish understanding.

## What the first dreams cost

Each dream was a fresh solo session with the same assignment, an evidence directory and an initially empty shared directory. The transcript controls include visible exchanges, tool calls, results, grading feedback and metrics, not hidden reasoning. The matched transcript contains the note-writing command. The notes-only dream received the file instead of the records, not in addition to them.

| Dream source | Evidence bytes | Shared bytes | Seconds | Input incl. cache | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|
| [A and B's episode files](episodic/consolidate-solo-judgment-files.trace-audit.md.txt) (only B wrote) | 500 | 1,182 | 20.751 | 3,751 | 3,751 | 634 |
| [Same A and B's records](episodic/consolidate-solo-judgment-raw.trace-audit.md.txt) | 23,996 | 1,834 | 24.845 | 13,047 | 6,135 | 806 |
| [Offer-only records](episodic/consolidate-solo-offer-raw.MEMORY.md.txt) and resulting [helper](episodic/consolidate-solo-offer-raw.trace_audit.py.txt) | 19,154 | 4,073 | 48.381 | 22,207 | 8,755 | 1,794 |

The matched notes-only dream used 38.9% less uncached input and took 4.094 seconds less than the transcript dream. The roughly 48-fold difference in evidence bytes is **not** a 48-fold reduction in model input. The model chose how much to read. The transcript dreams covered all nine definitions. The original episode and its dream both described how to count foreground jobs but didn't tie that calculation to the requested name `handoffs`.

## How well did later sessions do?

Each row represents two fresh recall sessions and one fresh Go implementation, with **any dream charged once**. All eight rows use the same evaluation inputs. The middle four use the same two earlier `judgment` sessions. The last two use a separate pair (`offer`). Timings exclude the working sessions above and external grading. The [offline report](README.md#check-the-two-stage-experiment) also gives use-only and full preparation totals. Don't sum strategy rows that share preparation.

| What the reader could open | Recall fields on the two traces | Exact replies | Go cases passed | Seconds | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|
| Bare agent | 4 + 4 | 0/2 | 0/4 | 61.552 | 16,508 | 1,437 |
| Empty folder | 4 + 4 | 0/2 | 0/4 | 74.475 | 14,724 | 2,276 |
| Original episode | 7 + 3 | 0/2 | 4/4 | 93.132 | 16,022 | 2,704 |
| Dream from episode | 6 + 3 | 0/2 | 3/4 | 111.849 | 19,753 | 3,389 |
| Original records | 9 + 9 | 2/2 | 4/4 | 85.885 | 19,541 | 2,542 |
| Dream from records | 9 + 9 | 2/2 | 4/4 | 97.280 | 20,000 | 3,043 |
| Offer-only records | 9 + 9 | 2/2 | 4/4 | 76.424 | 17,352 | 2,146 |
| Dream from offer-only records | 9 + 9 | 2/2 | 4/4 | 110.498 | 22,145 | 3,531 |

The recall request allowed `null`. With the notes-only dream, the first reader left `handoffs` unknown and got `job_ms` and `both_ms` wrong. On the second trace both the episode and its dream led to six unknowns, including `handoffs` and all five fields from A. Missing conventions are not necessarily reasoning errors. The model can also infer correct values without having seen a convention.

For the [Go command](episodic/main.go.txt), each reader got the same starter and sample, plus one explicit change: measure acknowledgment from delivery. All eight programs got that change right on all four hidden inputs. The program using the original episode scored 36/36. The one using its dream scored 34/36, missing `job_ms` and `both_ms` on the synthetic overlapping trace. The other three inputs came from real runs. These are four checks of **one program per treatment**, not four independent projects. The published rows contain field grades, not the candidate source.

The smaller dream saved only 247 uncached tokens across creation and use versus its transcript counterpart, while using 346 more output tokens and taking 14.569 seconds longer at lower accuracy. **At equal success**, both direct-record treatments took less total time and used fewer uncached and output tokens than their corresponding transcript dreams. There was just one attempt per condition.

## Can a second dream update an existing memory?

This [follow-up](EPISODIC_UPDATE.md) was chosen after seeing the pilot's omissions. A new task explicitly set a rule for future audits, changing `ack_ms` and defining `job_ms` and `both_ms`. The working agent got 3/3 and saved a [284-byte episode](episodic/practiceC-solo-judgment.trace-audits.md.txt) **before** feedback. The existing shared file was unchanged with no observed access by that working agent.

The second dream read the new episode and the [previous 1,182-byte memory](episodic/consolidate-solo-judgment-files.trace-audit.md.txt), without a transcript. It wrote a [1,747-byte revision](episodic/consolidate-solo-revision.trace-audit.md.txt), explicitly replacing the obsolete rule, adding both timing definitions and keeping earlier counts. It took **18.389 seconds, 3,335 uncached input and 548 output tokens**.

Two fresh readers got the same unseen synthetic trace and the same five-field question without definitions. The old-memory reader got the unchanged `messages` and `worker_input` right, got `ack_ms` wrong and left the other two unknown (2/5). The revised-memory reader got all five right (5/5). This shows a correction survived the two-stage path. It doesn't establish that a dream was necessary: there was no third reader given the old store and new episode directly. One comparison doesn't measure retention over time.

## Scope and accounting

The December 22, 2026 [pilot](episodic.jsonl) used [this runner](https://github.com/bx2/GoHand/commit/63095c812dd81f153c7423231b047f5f68ab937d). The [update](update.jsonl) used [this revision](https://github.com/bx2/GoHand/commit/7cb9acd25996812f1c4232db9f834c950ba326e1). All 37 sessions finished: seven working sessions, four dreams and 26 evaluations. They made 185 recorded calls on `gpt-6.3-astra`, medium effort, standard speed, ChatGPT sign-in, one recorded attempt per call. First calls had no cache hits. No session used a worker, hit a deadline or needed a replacement.

Summed session time: 903.371 seconds, including feedback and reflection but excluding setup and external grading. Total input: 430,374 tokens, including 240,230 cached and 190,144 uncached. Output: 25,535 tokens. These aren't dollar or subscription costs. This is separate from the [original seven studies](RESULTS.md). No live user conversation, mandatory retrieval, scheduler, background concurrency or production installation was involved.
