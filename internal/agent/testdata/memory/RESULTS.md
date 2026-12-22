# When did GoHand use experience?

**Start with the bare agent. Make the evidence it lacks available.** On self-contained tasks a single agent already got every answer right. When the request relied on earlier conventions, all 23 completed answers with that history were exact versus none of 17 without it. A file of earlier exchanges was enough. This is evidence for access to missing information, not for always loading memories or scheduling reflection.

The [coding comparison](#prior-work-on-the-same-codebase) favored the original reports over their summary in both matched attempts. [Coordination advice](#did-the-coordination-lesson-change-the-handoff) changed how often parents messaged workers, not their measured accuracy. Ordinary agents [fixed stored tools](#an-ordinary-session-repaired-the-stored-procedure) without another dream. A dream with a useful script finally [recovered its time](#when-did-the-dream-pay-for-itself) on the ninth similar synthetic audit versus raw history. That narrow result doesn't justify a default policy.

[Reproduce the measurements](README.md) or [check the accounting and limits](#what-the-campaign-counted). All seven comparisons are test-only.

## A bare agent already solved the self-contained tasks

The [pilot](PLAN.md) had 20 practice sessions, eight reflections and 60 fresh evaluations on December 22, 2026. **All 60 evaluations passed.** The 40 audit requests specified all nine definitions. The 20 patches passed focused candidate and held-back tests on the [historical TTFP CLI change](https://github.com/bx2/GoHand/commit/d4a8c95f83774426f5c224259417410ba68197d6). This isn't a claim that every patch passed the whole project test suite.

The exact **Bash-only, no-memory baseline** took 72.2 seconds across the two audits and the CLI fix, with 14 model calls, 18,862 uncached input tokens and 2,020 output. No preparation was needed to solve them. Offering workers without memory took 71.5 seconds, but the model didn't start any. Asking for at least one worker without memory took 103.0 seconds and 42,821 uncached tokens. Giving the solo agent a dream instead took 77.6 seconds in use, plus 57.0 seconds for reflection and the two earlier sessions if not already available.

Each row below covers 15 evaluation sessions: three tasks under the same five memory conditions. These are matched totals excluding preparation, not 15 independent projects. The [offline report](README.md) also gives the individual memory comparisons including setup.

| Offered to the working agent | Delegated | Passed | Seconds | Calls | Input | Cached | Uncached | Output |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Bash only | 0/15 | 15/15 | 404.9 | 79 | 247,847 | 156,928 | 90,919 | 10,147 |
| Bash and parallel shell | 0/15 | 15/15 | 376.0 | 77 | 246,850 | 153,235 | 93,615 | 9,768 |
| Optional workers | 0/15 | 15/15 | 370.4 | 77 | 289,023 | 181,006 | 108,017 | 9,336 |
| Same tools, one worker requested | 15/15 | 15/15 | 556.8 | 186 | 743,466 | 508,288 | 235,178 | 23,523 |

Requesting workers took 37.5% longer overall than Bash only, with 2.59 times the uncached input and 2.32 times the output. The median for the five CLI attempts was 52.0 seconds with a requested worker versus 36.8 seconds for Bash only. No agent used `parallel`. The lower observed times in the two middle rows therefore don't show that concurrency helped. Only one attempt per task and condition was made. These tasks were small enough for a single agent to finish quickly.

None of the 12 practice sessions given a memory directory left any files, even after grading feedback. Consequently the notes-only condition started empty, and both kinds of dreams started from empty folders and different pairs of successful transcripts. They test reflection on experience, **not** whether dreaming improves existing notes.

All eight dreams wrote files. The 24 evaluations that started with those files showed neither a changed access time on a restored file nor a tool argument referencing the memory location. No evaluation changed the stored contents. The same-rule and changed-rule answers therefore show that the model could solve these questions directly, not that it followed or corrected previous advice. The [access probe](../../memory_study_darwin_test.go) distinguishes a read file from an unread one in the same shell; it doesn't measure understanding. There is no demonstrated payback for the 365.2 seconds, 71,394 uncached input and 11,779 output spent dreaming in this first block.

## What the agents produced during reflection

In six dreams the model independently created a Python helper and a note. Running the six scripts directly on both new traces returned **9/9 fields in all 12 executions** under the practiced definitions. Regrading the second trace with six new definitions returned **3/9 for each script**. That is a test of blind reuse, not an observed model failure. The [scores](artifacts/scores.json) are checked against the exact scripts, not a reconstruction of their algorithms.

The [solo dream](artifacts/dream-solo-dream.MEMORY.md.txt) asserted that the practice prompts and accepted answers named ten fields. Both requests and both submitted objects had nine. Its script got nine right on both new traces. The note was kept as written, not silently corrected before evaluation.

The two dreams based on requested-worker histories wrote [coordination notes](artifacts/dream-requested-dream.MEMORY.md.txt) instead of scripts. Each identified real errors that the parent scores had hidden. For example, an assignment asking for `ack_ms` didn't say which event started the interval. One worker returned the absolute timestamp 7,140 instead of 7,140 − 3,558 = 3,582 ms. Another used delivery instead of update. The [other dream](artifacts/dream-requested-both.MEMORY.md.txt) noticed gross input reported in place of uncached input. Both recommended including exact definitions in assignments. No study prompt told them what lesson to write.

Review of the original five requested-worker practice sessions found a worker value inconsistent with the reference in each, despite five perfect parent answers. A worker may have a reasonable interpretation of an ambiguous assignment. This is a distinction between agreement with the task definition and the worker's ability to calculate.

The [88 measurements](study.jsonl) reconcile to 603 model calls: 2,098,851 input tokens, 1,364,087 cached and 77,750 output. All first requests reported zero cache hits and all 603 calls recorded one attempt. All 43 queued transfers had receipts: 20 assignments, 20 reports and three direct messages. A receipt records routing, not that the model acted. The pilot used [this revision](https://github.com/bx2/GoHand/commit/68cdf05c923973f07c69343c07fbcd3cacba3745).

## When a question depends on earlier conventions

The [recall comparison](RECALL.md) asked for the same nine fields on two unseen traces without specifying how this team defines them. It explicitly referred to previous audits and allowed `null`. Some fields can reasonably be interpreted more than one way. This tests access to a missing convention, not general intelligence or a spontaneous decision to recall an unrelated experience.

All 18 sessions with files showed access, unlike the 0/24 in the self-contained pilot. All 23 submitted answers with relevant history, including five given earlier requests and feedback in the prompt, matched all nine fields. None of the 17 submitted answers without that information did. Among those 17, all got the number of active workers, peak, messages and worker coverage right. None matched worker input, handoffs or acknowledgement latency. Sixteen marked handoffs unknown. Missing a private definition isn't necessarily a reasoning error.

The [42 attempts](recall.jsonl) cover two traces for each of three executors per row. All seven sources had the same tasks and tools for a given executor. None of 14 optional-worker sessions delegated. All 14 requested teams did. The [report](README.md) includes cache and output accounting and charges setup separately. Seconds here are sums of observed elapsed time, not predictions.

| Earlier experience | Exact/attempted | Timed out | Correct fields on completed runs | Held-out seconds | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|
| None | 0/6 | 0 | 26/54 | 291.8 | 61,553 | 13,725 |
| Blank directory | 0/6 | 0 | 28/54 | 166.5 | 57,910 | 5,935 |
| Agent-maintained directory (still empty) | 0/6 | 1 | 24/45 | 338.8 | 49,874 | 3,538 |
| Original practice records in a file | 6/6 | 0 | 54/54 | 146.8 | 52,531 | 4,920 |
| Requests and feedback in the prompt | 5/6 | 1 | 45/45 | 341.1 | 38,067 | 3,599 |
| Dream from the same practice records | 6/6 | 0 | 54/54 | 109.1 | 40,888 | 3,957 |
| Dream from the notes-arm records | 6/6 | 0 | 54/54 | 107.9 | 42,051 | 4,024 |

**A file of prior exchanges was enough for accuracy.** The matched dream saved 37.7 seconds and 11,643 uncached tokens in use. Creating three dreams took 139.2 seconds, 29,439 uncached tokens and 4,436 output tokens. Charging practice and reflection once per executor, the original records cost 294.8 seconds and 95,089 uncached tokens versus 396.2 seconds and 112,885 for the dreams. The separate notes-arm dreams come from different histories.

For Bash only, two correct answers took 47.1 seconds with the raw file versus 23.8 with the dream. The dream alone cost 57.0 seconds. At the observed mean saving, the fifth similar use would recover the time, uncached input and output, compared with raw history. Compared with inline requests and feedback it would take nine uses to recover the time. This extrapolates from **two** tasks. The [later synthetic repeat test](#when-did-the-dream-pay-for-itself) did not confirm the five-use estimate. With requested workers the two dream trials took 61.5 seconds versus 56.5 with raw records and used more output, though less uncached input. That time investment would not pay back at the observed rate.

### Communication and incomplete attempts

Four requested teams used the two coordination notes. All four parents sent a follow-up that matched their note's advice: either label operands and break down messages or give the exact definitions and component totals. Each worker supplied all nine correct figures. Both workers given shared raw history also got the figures they reported right. On the first inline trial the parent had the earlier definitions but only passed three field names. The fresh worker reported three incompatible values. The parent still got 9/9. These are manual checks of the local exchanges, not claims that a correct worker response caused a correct parent answer.

On the second raw trial the parent replied 2.3 seconds before the worker finished. On the second dream trial the worker sent the numbers directly before its final report. Neither final report had a receipt. On the second no-history trial the parent had one 150.7-second generation with 7,432 output tokens. A worker report waited 108.4 seconds to enter context. The same parent still produced a 4/9 answer within the deadline. The [individual routes](recall.jsonl) distinguish these cases.

Cases 22 and 28 (second trace, requested worker, empty notes or inline feedback) stopped at four minutes. Each assignment arrived within 17 ms. Neither worker recorded a completed model call. The parents recorded six and five calls respectively. These are two incomplete attempts, not 18 incorrect fields. Their stopped-worker reports account for two more missing receipts. Their time and all recorded usage are included; any unreported use is unknown. The logs don't establish why the calls didn't complete. Both stops were inspected, then only unattempted cases were resumed from the [same build](https://github.com/bx2/GoHand/commit/6113bba0d244a748ee04bcfbf12ee4a8208aa090). No replacement trials were counted.

## Showing filenames changed what agents opened

The [discovery comparison](DISCOVERY.md) held the files fixed within each executor. Each presentation had nine attempts: three questions × Bash only, optional workers and a requested team. Every one of the [27 answers](discovery.jsonl) scored 9/9. No optional-worker run delegated. All nine requested teams did. No session changed its snapshot. The [offline check](../../memory_discovery_darwin_test.go) rebuilds the exact user requests from the archived artifacts and compares their hashes with the [recorded run](https://github.com/bx2/GoHand/commit/3acc74095e44e8be4f2bcf447ccee905cf157d13).

| What the parent saw | File access | Same rules | Recall | Changed rules | Total | Calls | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Directory path | 3/9 | 55.6 s | 49.0 s | 55.5 s | 160.1 s | 56 | 65,179 | 5,408 |
| Path and filenames | 9/9 | 41.2 s | 50.4 s | 48.8 s | 140.4 s | 51 | 50,055 | 4,715 |
| Also the Markdown note | 6/9 | 35.7 s | 37.2 s | 67.5 s | 140.4 s | 46 | 41,424 | 5,484 |

Seconds are totals over three attempts per question, excluding shared preparation. The path alone led to recorded file access only in the three questions about prior conventions. **Listing filenames was enough to elicit access even on the six self-contained questions.** The list used 23% less uncached input than the path alone overall, with no change in accuracy. This doesn't establish that automatically scanning directories saves tokens on unrelated tasks. Each folder had just one or two relevant files. No trial here measured a large, mixed or untrusted store.

When the Markdown note was already visible, only the six trials with a separate helper showed file access. The three requested-team histories had no separate helper. On the changed definitions, showing the note took longer in aggregate than the other presentations, even though no parent returned a stale answer. File access is an observation about the session, not evidence that a specific participant read a note, executed code or believed it.

### Where worker and parent answers diverged

A [manual review](handoffs.csv) compared three fields often lost in handoffs: acknowledgement latency, message count and worker input. These are **exploratory** checks, selected after observing errors. The review covers the five requested teams in practice, 14 in recall and nine in discovery. Pilot evaluations didn't retain the original worker wording. Don't treat the three blocks as a matched comparison. The [offline scorer](handoffs.py) recomputes the reference figures from the original traces, not from parent answers.

Each row represents one assignment to one worker. `definition` means the first assignment gave a calculation for at least one of the three fields. `lookup` means it referred to prior definitions, files or a search for evidence without spelling out the calculation. `unspecified` includes field names or a reference to user requirements without a definition or lookup direction. These labels describe what the parent said, not everything a worker could access. Later messages are scored from the journal, separately from this label.

The numeric columns transcribe the worker's explicit picks, including a named field in preference to an alternative calculation or a direct reply in the requested order. Times are milliseconds. A `?` means multiple interpretations without a choice. Blank means no identifiable aggregate choice, including fields not asked for, replies giving only per-worker values, and two timeouts. Neither counts as a conflict. Raw conversations remain local; anyone can rescore the transcriptions, not independently audit the manual interpretation from these files alone.

Of the 58 numeric picks, 44 matched and 14 conflicted. Four more were unresolved and 22 unscored. **Eight of the nine parents with a conflicting worker value still answered exactly.** For example, under changed definitions the filename-only parent requested three fields by name. Its worker reported 4,940 ms and 13 messages, consistent with the older definitions. The required answers were 2,754 ms and six messages. When the parent that saw the Markdown note explicitly passed the new formulas, its worker returned the current values. All three parents in that question got 9/9. Seeing old values does not prove that the worker copied them from memory.

## Prior work on the same codebase

All six [settings migration](PROJECT.md) patches passed the focused candidate and held-back checks. **Five sessions completed.** The team without history hit the shared request ceiling before a final answer. The grader still ran against its workspace. Its 238.6 seconds measure time to stop, not successful delivery. Nothing was rerun or silently dropped. This block used [this revision](https://github.com/bx2/GoHand/commit/603556ee53280d874815b0e48274e5c4d0d9ae38) and a fresh checkout for each task. Don't pool it with earlier warmed or interrupted attempts at the same migration.

| Executor | Earlier evidence | Seconds | Workers | Calls | Uncached input | Output | Session |
|---|---|---:|---:|---:|---:|---:|---|
| Bash only | None | 351.6 | 0 | 34 | 64,740 | 13,087 | Done |
| Bash only | Two reports | 292.8 | 0 | 28 | 58,419 | 11,368 | Done |
| Bash only | Dream | 365.6 | 0 | 36 | 61,314 | 13,691 | Done |
| Optional workers | None | 238.6 | 3 | 90 | 164,019 | 19,113 | Call limit |
| Optional workers | Two reports | 264.9 | 2 | 72 | 110,004 | 18,205 | Done |
| Optional workers | Dream | 330.3 | 2 | 80 | 114,329 | 18,388 | Done |

The reports and the dream were presented inline. Both came from the same two earlier records. The shorter note added 203 input tokens to each first request versus 643 for the reports. **The shorter prompt didn't translate into cheaper work.** Both runs with the original reports finished sooner and used less uncached input and output than the corresponding run with the note. With the reports, the team took 27.9 seconds less than solo but used 88% more uncached input. Each cell has one observation. The target order and model variability could affect all these differences.

The [nine records](project.jsonl) distinguish elapsed time, root reply or stop, worker execution, messages and per-call costs. All three team-enabled migration attempts independently assigned diagnostics and documentation to separate fresh workers. In both two-worker runs the workers asked for missing requirements, which the parent supplied. Both runs also used the `parallel` shell tool once. The no-history parent started a third fresh worker for CLI advice and tests. The three workers finished and accounted for 58 calls and 114,020 uncached input tokens. All 17 messages, including assignments and final reports, had receipts. The controller blocked the 91st credential check after 90 recorded model calls. This is a fixed budget shared by the team, not evidence that the extra worker or absence of history caused a failure.

### What the earlier reports cost

The two precursor sessions used 367.0 seconds, 67,898 uncached input and 12,892 output. Neither delegated. The grouped-defaults change passed. The missing-override change passed its focused checks but broke compilation with the original tests: `resume_test.go:84` expected two return values from `agent.CreateSession`, while the candidate supplied three. That run does not establish whether the fallback itself worked. The failure grade went into the history; the build diagnostic did not. The note warned against treating targeted tests as proof of the whole change, but didn't identify the specific error.

Reflection added 6.5 seconds, 1,038 uncached input and 195 output. If the earlier tasks existed anyway, only that extra work belongs to the dream. If done solely to prepare for this migration, even the faster reports-only team would require 632.0 seconds and 177,902 uncached input including preparation, versus 351.6 seconds and 64,740 for the bare baseline. The [report](README.md) charges each strategy for its prerequisites once. The private reports and note were checked against the six request hashes and aren't in the export.

## Did the coordination lesson change the handoff?

A [second comparison](LESSONS.md) kept the two notes' definitions and varied only the incident and the advice. All 12 attempts were new, including four with the full notes. All used the same recall request with a worker explicitly requested. All 12 parents launched one fresh worker and returned all nine correct figures. **Follow-ups changed, but neither answer accuracy nor agreement on the three measured worker values improved.**

| Note content | Sessions with a follow-up | Received | Worker figures correct | Seconds | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|
| Definitions only | 0/4 | — | 12/12 | 127.7 | 53,683 | 6,018 |
| Also the earlier mistake | 0/4 | — | 12/12 | 114.2 | 49,985 | 5,694 |
| Also the dream's advice | 3/4 | 3/3 | 12/12 | 134.6 | 59,745 | 6,533 |

Every first assignment referred to earlier definitions or a lookup, without giving the formula. Both participants in every session used a shell tool referencing the memory location. All 12 sessions showed access and left the files unchanged. All three follow-ups matched the note's advice: one asked for labeled latency operands and the message breakdown, two requested component totals. They reached worker context 2.6–3.3 seconds after sending. No worker was penalized for a smaller assignment: one was asked for only the three [scored figures](lesson-handoffs.csv).

The [new records](lesson.jsonl) cover only two notes and two traces, using [this revision](https://github.com/bx2/GoHand/commit/c686f54588950fc437cf9c858ee06c8f0c7d05fd). The earlier four full-note observations motivated the test and aren't in the table. Advice, note length and model variation could all affect communication. These data do not establish that the additional messages were needed, that more communication is generally bad, or that a team could infer these conventions without the shared definitions.

## An ordinary session repaired the stored procedure

All six original helpers tried to iterate over `workers` without handling `null`. Four other real traces had a null roster. Run unchanged in the offline sandbox, the six programs failed in **24 of 24** combinations on those traces. That's an actual defect in the saved programs, not a mistake by an agent using them. The other two nonpractice traces with lists passed across all six programs.

The [repair comparison](REPAIR.md) started with two of those original folders, one from each of the solo and optional-worker histories. Every session in this new block was Bash-only. Neither working agent was asked to save anything. Both calculated the right answer on the null roster without a recorded `NoneType` iteration error. Both retained the same one-line repair after feedback: iterate over an empty list when the roster is null. One restored the original helper before submitting the answer, then saved the repair after receiving the grade. A later working session also [corrected the earlier ten-field claim](artifacts/practice2-solo-solo-learn.MEMORY.md.txt). Contrast this with the initial pilot: agents didn't create notes in an empty directory, but they maintained a relevant tool they found there. This wasn't a controlled comparison of empty versus populated directories on identical work.

The [two](artifacts/dream-solo-auto-learn.README.md.txt) [second dreams](artifacts/dream-solo-solo-learn.MEMORY.md.txt) rewrote the notes, leaving both repaired helpers byte-for-byte unchanged. The [snapshot test](../../memory_repair_darwin_test.go) checks the intermediate files against the hashes. The [offline replay](../../memory_scripts_darwin_test.go) checks both [saved](artifacts/practice2-solo-solo-learn.py.txt) [repairs](artifacts/practice2-solo-auto-learn.py.txt) on all ten real traces. Both scored 9/9 on every trace under the practiced definitions, but only 3/9 on the changed definitions. The repair fixed a missing list, not a change of meaning.

| Folder given to fresh sessions | Exact | Seconds | Calls | Uncached input | Output |
|---|---:|---:|---:|---:|---:|
| Original, before repair | 4/4 | 33.8 | 12 | 12,352 | 739 |
| After ordinary sessions | 4/4 | 37.9 | 14 | 15,152 | 738 |
| After a second dream | 4/4 | 38.0 | 14 | 14,900 | 733 |

**A better script did not yield a better measured outcome for the agent.** All twelve sessions showed file access, and none left a changed file or a tool result with the observed exception text. The [18 records](repair.jsonl) can't tell whether each evaluator ran the helper, adapted it temporarily or simply read the note. Don't attribute the good answers to a particular route. Preparation added 67.2 seconds and 19,720 uncached tokens for ordinary work including feedback, then 60.3 seconds and 15,730 uncached tokens for the second dreams. These are additional to the original pilot. See the [tested revision](https://github.com/bx2/GoHand/commit/8f52fbf77d587a5d5dfd7fa11120c617e3ed38f6).

## When did the dream pay for itself?

The [repeat test](REPEAT.md) used nine new synthetic traces and one frozen solo history. These are similar inputs with the original definitions, not nine coding projects. Each question started a fresh Bash-only session. The [27 attempts](repeat.jsonl) used [this revision](https://github.com/bx2/GoHand/commit/884663ba71e81249935013e5632271b22168bc04). The same two earlier sessions are common to each source and excluded here. The dream rows include its original creation cost once: 57.029 seconds, 10,693 uncached input tokens and 1,924 output. See the [offline report](README.md) for all three cost boundaries.

| Attempts | Source | Exact | Seconds including reflection | Uncached input | Output |
|---:|---|---:|---:|---:|---:|
| 5 | Original records | 5/5 | 85.4 | 23,827 | 2,541 |
| 5 | Requests and feedback inline | 5/5 | 78.5 | 26,678 | 2,164 |
| 5 | Dream | 5/5 | 109.1 | 27,686 | 3,002 |
| 9 | Original records | 9/9 | 160.4 | 43,224 | 4,745 |
| 9 | Requests and feedback inline | 8/9 | 366.7 | 40,811 recorded | 3,502 recorded |
| 9 | Dream | 9/9 | 154.4 | 43,147 | 3,887 |

**Five uses were not enough.** Compared with the original records, the dream first recovered output tokens on use seven, uncached input on eight and elapsed time on nine. In use alone the dream was faster on every matched audit, 97.328 seconds in total versus 160.429. Including its creation, the net advantage after nine uses was just **6.072 seconds, 77 uncached input tokens and 858 output tokens**. Total input including cache was higher with reflection (104,442 versus 89,652). These are observed crossings, not a threshold for enabling dreams. One dream, related tasks and a small final margin make the estimate fragile.

On the seventh inline attempt the first request reached the four-minute deadline without a completed model call. No cause was established. The totals include its time but not an estimate of unreported usage. Only cases 21–27 resumed from the same binary. Don't infer payback against this incomplete arm. On the eight tasks where inline and dream both succeeded, inline took 126.7 seconds versus 143.3 with the dream charged once. This excludes the interruption from both sides of that paired comparison, not from the campaign accounting.

## What the campaign counted

The seven blocks ran on December 22, 2026. There were **223 root sessions**: 26 practice or precursor tasks, 11 reflections and 186 evaluations. The [offline report](README.md) counts each once, including trial time to three deadlines and one request ceiling. It does not sum strategies that reuse earlier work. Session elapsed times totaled 7,954.3 seconds, excluding external setup and patch grading. This is measured work time, not the length of the wall-clock study. No evaluation supplied its answer to the next one.

All 1,728 recorded model calls used `gpt-6.3-astra`, medium effort, standard speed and ChatGPT sign-in. There were 1,348 root calls and 380 worker calls, with one recorded attempt apiece and no first-call cache hit in the 222 sessions with a completed call. Totals: 12,391,717 input tokens, 10,157,904 cached, 2,233,813 uncached and 274,189 output. The 11 reflections account for 59 of those calls, 431.9 seconds, 88,162 uncached input and 14,106 output. These counts describe the benchmark, not the development conversation or any unreported use. They aren't a dollar or subscription quota estimate.

Of 48 working sessions offering delegation without asking for it, only the three settings migrations delegated. All 55 sessions with a worker explicitly requested started one. Across the campaign there were 62 workers (61 fresh, one fork), not 62 additional root sessions. The journal matched receipts to all 62 assignments, all 38 direct messages and 58 of 62 completion reports. The four unmatched reports are explained in [the recall section](#communication-and-incomplete-attempts). Delivery is not evidence that a worker improved an answer.

These are exploratory comparisons on one model, a small number of historical tasks and many variations of related traces. Most cells have a single observation. Some later questions were chosen because of earlier results. They don't estimate the prevalence of recurring work, the cost of searching a large archive, or the long-term value of maintaining it.
