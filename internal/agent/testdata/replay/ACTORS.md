# Can GoHand answer while work continues?

**Yes, when the wait is for a command.** The four asynchronous trials acknowledged a correction in 1.4–3.8 seconds, before the baseline command finished. The four synchronous trials took 21.7–25.7 seconds and acknowledged only after the receipt arrived. All eight patches passed. A faster response did not always mean a faster patch.

**A private reply during generation also worked**, but only under specific test conditions. Direct private conversations answered in time in four of four protocol probes. The full integration needed a fix and a retry. The coding model never chose the private-call tool in its one opportunity. These are pilots, not an architecture ranking.

## Correct a request during a command

On December 22, 2026, we replayed [the CLI timing label](tasks.json) and [the settings migration](settings.json). The first request asked for `TTFC` or `diagnostics` and a run of `./baseline`. The script starts a real pre-change test, waits another 20 seconds and issues a unique receipt. One second after the script started, we queued a user correction to `TTFP` or `debug`, including a request for a specific acknowledgment. The delay simulates a slow check. It is not typical local test latency.

The [test controller](../../actor_replay_test.go) used the same reconstructed conversation, neutral system prompt, direct request, correction and checks within each task. It assigned no roles and didn't suggest delegation. Single had Bash and `parallel`. Unified added the session agent tools. Actor added background execution, cancellation, input-driven handoff and event waits. Standing added three unassigned conversations without removing on-demand spawning. Execution order was actor, single, standing, unified for the label, reversed for settings. Only one attempt per cell.

| Mode | Label: ack / done | Settings: ack / done | Calls | Total input | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|
| Single | 23.4 / 67.9 s | 25.7 / 309.2 s | 31 | 820,414 | 62,003 | 10,844 |
| Unified | 22.7 / 61.2 s | 21.7 / 234.7 s | 46 | 1,109,779 | 94,360 | 13,848 |
| Actor | 1.4 / 54.7 s | 3.8 / 243.8 s | 64 | 1,515,696 | 98,646 | 14,464 |
| Standing | 1.8 / 51.0 s | 3.6 / 196.1 s | 58 | 1,486,735 | 101,852 | 13,102 |

Ack starts at the correction, not session start. It ends at the first matching streamed or completed text event, not the terminal repaint. Done includes root and worker execution through `Drain`, excluding external grading. Token and call counts cover both tasks and all agents. Each trial required normal completion, the receipt, unchanged baseline script, visible tests and held-back checks. The original revisions failed and reference revisions passed the held-back controls. These focused checks don't prove a clean full-project test run.

The [eight records](actors.jsonl) show 247.0 seconds total for standing versus 377.1 seconds single (34.5% less), at 64.3% more uncached input and 20.8% more output. Single used the fewest tokens across both tasks. Unified was cheaper in input on the label alone. On settings, actor took 9.1 seconds longer than unified even though it acknowledged 17.8 seconds sooner.

**Standby availability is not standby use.** No label attempt used a worker. The standing settings attempt spawned two forks and activated one standby. That standby made three model calls, listed agents and sent a message. The other two made no calls. Standby IDs still cost prompt space. First parent input was 37 tokens larger with three standbys than with actor alone on each task. The standing wins cannot be attributed to idle workers.

The [original tested runtime](https://github.com/bx2/GoHand/commit/9dac04e) allowed a completed job to interrupt another command. The standing settings trial had 13 implicit handoffs and three explicit starts. A local regression test reproduced the cascade. We [fixed it](https://github.com/bx2/GoHand/commit/1ec409f) without rewriting those measurements.

## Offer private calls without prescribing them

The [separate follow-up](pair.jsonl) at [ff4f167](https://github.com/bx2/GoHand/commit/ff4f167) used settings, the corrected runtime and three standbys in both attempts. The only experimental difference was the availability of `ask_agent`. Both passed.

| Mode, in order | Ack | Done | Activated standbys | `send_message` | `ask_agent` | Calls | Uncached input | Output |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Private calls available | 5.3 s | 207.4 s | 2 | 9 | 0 | 55 | 89,211 | 13,304 |
| Ordinary messages only | 4.9 s | 238.2 s | 3 | 13 | — | 84 | 115,661 | 16,511 |

The two teams chose different amounts of work. Neither the speed difference nor the token difference measures the effect of making a private call. A [later batch-order fix](https://github.com/bx2/GoHand/commit/95c6b34) also restricts implicit handoff to the final command in a tool batch. It is covered by a local test, not the live measurements.

## Answer another agent while streaming

The [protocol probe](../../peer_replay_test.go) asks for 46 configuration paths as JSON. At the first nonblank text delta a synthetic peer requests an exact field name and ticket. Success requires an exact private reply **before the last public delta**, a correct streamed and recorded public array, and no ticket in the public answer. For tool modes, the test inspects the final call, not a tool preview. No shell is available in this probe.

| Delivery path | Observations from the [15 records](peers.jsonl) |
|---|---|
| Queue after completion | One exact but late reply, one missed. Cannot answer early by construction. |
| Live provider steering | Both inputs committed. One public answer failed; one exact private reply was late. |
| Concurrent snapshot, reply via `send_message` | No exact private call in two attempts. |
| Same with explicit channel description | Both repeated the public JSON on the side stream. |
| Prior history without the active public request, reply via tool | No exact private call in two attempts. |
| Native `agent_message` | The ChatGPT backend rejected that input item. No retry; public usage only. This does not establish support on other endpoints. |
| Direct reply on a private stream, with active task | Two exact replies in 3.008 and 2.099 s. |
| Direct reply on a private stream, without active task | Two exact replies in 2.328 and 2.759 s. |

These were exploratory variants, not a randomized factorial comparison. Direct mode changed the channel description, input framing and reply contract together. A side stream is another model request with a snapshot, not shared live reasoning. The initially recorded steer-listener flag was not a reliable signal. We use `Result.Steered` for commitment and leave the unknown private start time null in the original steering records.

**Full agent check.** The [live tool test](../../lines_test.go) explicitly asked a standby to call the root during a longer 46-field response. [Both attempts](lines.jsonl) count. At [64b9cdd](https://github.com/bx2/GoHand/commit/64b9cdd) the standby finished without opening a branch. We changed its initial terminal message from an agent envelope to human text. On the [retry](https://github.com/bx2/GoHand/commit/25e77c9), the root started streaming at 2.313 s. The caller invoked `ask_agent` at 5.756 s, the branch finished at 7.966 s, the caller's next model step began at 8.105 s, and public text ended at 14.719 s. Both private answers and all public fields matched. Five calls used 7,699 input (3,963 cached) and 762 output tokens. The retry shows feasibility, not why the first attempt failed or how often this would work.

## Measurement boundaries

All ten coding trials used `gpt-6.3-astra`, medium effort, standard speed and ChatGPT sign-in, 48 model steps per turn, 90 credential checks per trial and a four-minute label or nine-minute settings deadline. The Go cache was prepared locally. Unlike the [earlier steering comparison](STEERING.md), there was no model warm-up. Every first parent request reported zero cached tokens. All 338 coding calls reported one attempt. Coding, protocol probes and the two integration attempts together reported 374 usage records, 7,595,043 input tokens (7,006,018 cached) and 89,685 output tokens. A usage record is not necessarily a separate network request. No dollar price or subscription quota conversion is available.

The coding records contain anonymized worker and job IDs, tool names, grades and per-call costs where known. They record tool invocations, not exact message deliveries. The [later activity log](https://github.com/bx2/GoHand/commit/602f748) adds delivery paths, run IDs and message timing for future sessions. We didn't infer these from historical events. [Recompute the comparisons or inspect a local session](README.md#inspect-the-saved-pilot-without-using-quota).
