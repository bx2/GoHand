# GoHand responsiveness roadmap

## Phase 1: Improve everyday responsiveness

- [x] **Speed controls.** Let users choose Standard, Fast, or Ultrafast independently of reasoning effort. Use the tier OpenAI reports for cost estimates.
- [x] **Context windows.** Choose a window per model, restore it on resume, and block a smaller window if the conversation and reply reserve won't fit.
- [x] **Terminal controls.** Adjust effort, speed, and window size independently. Show context usage and the selected window size in the footer and give feedback at the limits.
- [x] **1A: Reuse WebSockets.** Send only new input when the previous response is available. Recover from the local transcript when the connection or earlier context changes.
- [x] **1B: Preview tool calls.** Show Bash and parallel command descriptions as they arrive. Keep previews separate from execution and history. Run commands only after the model finishes the call and GoHand validates the arguments.
- [x] **1C.1: Preconnect.** Open a WebSocket while the user types, without sending the draft or starting a model request. Keep a healthy existing connection.

Preconnect delivered the first text 479 ms sooner than a cold connection on the median of 102 matched prompts. Speculative request warming showed no clear additional benefit, and the model rejected prompt cache warming. Both speculative warmups were removed.

## Phase 2: Optimize long sessions

Evaluation complete. These results apply to `gpt-6.3-astra` with ChatGPT sign-in, tested on December 20, 2026.

### Shipped

- [x] **Show cache reuse and response times.** Check the footer, `/usage`, `/status`, or the session records. See [Check cache reuse and response time](docs/guide.md#check-cache-reuse-and-response-time).
- [x] **Preserve cached context across effort changes.** After a successful persistent response, keep the tool definitions and assistant message labels stable. The clock stays unavailable at ordinary effort levels. The first switch into persistent mode can still miss the cache.

In each direction, 20 of 20 matched histories had a cache hit, up from 7 of 20. The share of input tokens reused rose from 26.1% to 97.1% when switching from persistent to medium and from 25.5% to 96.9% when switching back. Neither direction showed a clear improvement in time to first token (TTFT).

### Evaluated and deferred

- **Explicit cache breakpoints and 12-hour retention.** The provider rejected both settings over WebSocket and HTTPS. With default caching, all eight histories reused as many tokens after 30 minutes as they did immediately. At one hour, only three had any cache reads. Revisit if the provider adds support.
- **Native OpenAI compaction.** Keep GoHand’s current summaries and recent messages. Across 14 histories, native whole-history compaction took a median 13.9 seconds versus 37.5 seconds for GoHand, but recovered only 12 of 54 file references versus GoHand’s 40. Keeping recent messages intact raised native recall to 34/54. Test task continuation before changing the default.

## Phase 3: Keep conversations responsive during parallel work

### Shipped

- [x] **Delegate work to background agents.** GoHand runs each worker on a separate connection. Workers can edit files, use a different model or reasoning effort, and continue across turns. Use `/subagents` to check progress and token counts, send a message, or stop a worker. See [Delegate tasks to background agents](docs/guide.md#delegate-tasks-to-background-agents).
- [x] **Fork a conversation locally.** Workers start fresh by default. A fork replays the parent’s conversation and attachments, which can increase input token usage.
- [x] **Respond while commands run.** GoHand can run a slow command in the background and respond to corrections before it finishes.

### Pilot results

In the [18-run coding pilot][pilot], each approach produced two passing patches in six attempts. Median elapsed time including timeouts was 108 seconds for one agent, 146 seconds with two fresh workers, and 124 seconds with two forked workers.

On a [larger settings migration][migration], the model chose to start two workers and finished in 270 seconds versus 334 seconds alone, using 58% more uncached input tokens. Both patches passed. One run per condition isn’t enough to establish a speedup.

In the [interruption pilot][interruptions], GoHand acknowledged corrections in 1.4–3.8 seconds with background commands versus 21.7–25.7 seconds with blocking commands (four trials each).

### Open questions

- [ ] **Next: When does delegation pay off?** Compare one agent using parallel commands with a model free to delegate on several unrelated features spanning multiple packages. Use the same prompts and regression checks, vary the run order, and record whether the model actually delegates.
- [ ] Test whether multiple conversations can share one WebSocket using separate streams.
- [ ] Explore forking a response chain without resending shared context. In the [ChatGPT sign-in pilot][connections], a second connection rejected the parent’s `previous_response_id`.

## Measure the results

Compare equivalent tasks at the same model, effort, and speed. Track time from submission to first visible text and first tool activity, time from tool completion to the next model output, and total task time. Report median and 95th-percentile latency alongside cache hits, cost, and task success. Keep local transport benchmarks separate from live model timings.

[pilot]: https://github.com/bx2/GoHand/blob/58d1146e3052964ab951d24ae8ddedbb8ca5988f/internal/agent/testdata/replay/PILOT.md
[migration]: https://github.com/bx2/GoHand/blob/58d1146e3052964ab951d24ae8ddedbb8ca5988f/internal/agent/testdata/replay/STEERING.md
[interruptions]: https://github.com/bx2/GoHand/blob/58d1146e3052964ab951d24ae8ddedbb8ca5988f/internal/agent/testdata/replay/ACTORS.md
[connections]: https://github.com/bx2/GoHand/blob/58d1146e3052964ab951d24ae8ddedbb8ca5988f/ROADMAP.md#phase-3-explore-new-capabilities
