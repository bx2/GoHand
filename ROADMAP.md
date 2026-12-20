# GoHand responsiveness roadmap

## Phase 1: Improve everyday responsiveness

- [x] **Speed controls.** Let users choose Standard, Fast, or Ultrafast independently of reasoning effort. Use the tier OpenAI reports for cost estimates.
- [x] **Context windows.** Choose a window per model, restore it on resume, and block a smaller window if the conversation and reply reserve won't fit.
- [x] **Terminal controls.** Adjust effort, speed, and window size independently. Show the selected size beside the usage meter and give feedback at the limits.
- [x] **1A: Reuse WebSockets.** Send only new input when the previous response is available. Recover from the local transcript when the connection or earlier context changes.
- [x] **1B: Preview tool calls.** Show Bash and parallel command descriptions as they arrive. Keep previews separate from execution and history. Run commands only after the model finishes the call and GoHand validates the arguments.
- [x] **1C.1: Preconnect.** Open a WebSocket while the user types, without sending the draft or starting a model request. Keep a healthy existing connection.
- [x] **1C.2: Prewarm requests.** Opt in to preparing instructions and tools without generating a response. Reuse the prepared ID only for matching settings on the same connection.
- [x] **1C.3: Offer prompt cache prewarming.** Opt in separately to prewarming initial context. Document [what gets sent before submission and what cache writes can cost](docs/configuration.md#choose-what-to-send-before-enter).

## Phase 2: Optimize long sessions

- [ ] Preserve cached context when changing reasoning effort on supported models.
- [ ] Evaluate explicit cache breakpoints for stable instructions and shared context.
- [ ] Evaluate extended cache retention for resumed sessions.
- [ ] Compare OpenAI's native context compaction with GoHand's local workflow for latency and fidelity.
- [x] Show cache reuse and response times in the terminal and session records.

## Phase 3: Explore new capabilities

- [ ] Try native parallel subagents, starting with independent read-only investigations.
- [ ] Run multiple conversations on one WebSocket using separate streams.
- [ ] Fork a response chain to explore alternatives without resending the shared context.

## Measure the results

Compare equivalent tasks at the same model, effort, and speed. Track time from submission to first visible text and first tool activity, time from tool completion to the next model output, and total task time. Report median and 95th-percentile latency alongside cache hits, cost, and task success. Keep local transport benchmarks separate from live model timings.
