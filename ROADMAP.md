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

## Phase 3: Explore new capabilities

- [ ] **Next: Check native parallel subagent support.** Verify what the API and ChatGPT sign-in allow, including concurrency, parent context reuse, and per-agent model and effort selection.
- [ ] Prototype independent read-only investigations. Compare task success, elapsed time, and token usage against one agent using parallel commands on the same historical tasks.
- [ ] If the prototype shows a benefit, add progress, cancellation, and per-agent usage reporting before considering write access.
- [ ] Run multiple conversations on one WebSocket using separate streams.
- [ ] Fork a response chain to explore alternatives without resending the shared context.

## Measure the results

Compare equivalent tasks at the same model, effort, and speed. Track time from submission to first visible text and first tool activity, time from tool completion to the next model output, and total task time. Report median and 95th-percentile latency alongside cache hits, cost, and task success. Keep local transport benchmarks separate from live model timings.
