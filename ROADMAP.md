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

- [x] **Check parallel subagent support.** Use client-side agent loops, not a provider-hosted subagent tool. In a December 21, 2026 pilot with `gpt-6.3-astra` and ChatGPT sign-in, 2, 4, and 8 simultaneous WebSocket requests all returned the expected marker. High and medium effort worked together. In the eight-request batch, the last stream started returning text before the first finished. All four requests sharing the warmed session and cache key reused 2,688 of 2,891 input tokens each; none of the four with fresh keys reported cache reads. A second connection rejected the parent's `previous_response_id`. These are synthetic observations, not a concurrency limit or a speedup estimate.
- [x] **Run independent agents in the background.** Parents and children can use Bash, `parallel`, and delegation. Each child has its own editable transcript and connection. See [Delegate tasks to background agents](docs/guide.md#delegate-tasks-to-background-agents). In a live smoke test, the parent and two children each used `parallel` to create two files. All six files had the expected contents.
- [x] **Fork a subagent locally.** Keep `fresh` as the default. Use `context: "fork"` to replay the current conversation and attachments up to the request that starts the agent. The child continues on its own connection.
- [x] **Compare single-agent and two-worker runs.** In an [18-run pilot](internal/agent/testdata/replay/PILOT.md), each mode produced two passing patches out of six. Median elapsed time including limits was 108 seconds for single, 146 for fresh and 124 for fork. Only 2 of 12 forked workers saw a cache hit on their first request. The pilot used short reconstructed histories and fixed assignments.
- [x] **Keep agents available across turns.** The parent can reply before workers finish. Agents can message each other, resume a conversation or stop a worker without losing its context. Use `/subagents` to open a worker directly. A [live two-turn test](internal/agent/testdata/replay/AUTONOMOUS.md#separate-live-protocol-check) verified that the same worker could finish and resume after the parent replied.
- [x] **Let the model decide whether to delegate.** In [six matched pairs](internal/agent/testdata/replay/AUTONOMOUS.md), the model started no workers in six opportunities. Five attempts passed with the tools available and four without. These results do not measure a delegation speedup.
- [x] **Try a larger feature with a warmed history.** In [four settings migration trials](internal/agent/testdata/replay/STEERING.md), all four patches passed. The unprompted parent started two workers, finished in 269.5 seconds versus 333.7 seconds alone, and used 58% more uncached input. Asking for delegation also produced two workers. One trial per condition cannot rank prompting policies.
- [x] **Answer during a command.** In an [interruption pilot](internal/agent/testdata/replay/ACTORS.md), the four asynchronous trials acknowledged a correction in 1.4–3.8 seconds, before a delayed baseline check finished. The four synchronous trials took 21.7–25.7 seconds. A separate live trial verified a private answer during a public reply. The coding agent didn't choose the private line in its one opportunity.
- [x] **Compare memory and reflection.** In [seven opt-in studies](internal/agent/testdata/memory/RESULTS.md), stored history helped when questions omitted local conventions. Direct reports beat a reflection on the same coding task in both solo and team runs. A reusable script recovered reflection time against raw history only on the ninth similar synthetic audit. Keep this experimental.
- [x] **Test two-stage memory.** In the [episode pilot and update](internal/agent/testdata/memory/EPISODIC_RESULTS.md), only one of four initial sessions with a private folder wrote a note. A later correction survived consolidation and improved one fresh reader's result from 2/5 to 5/5. These are sandbox results, not a feature in the app.
- [ ] **Next:** Repeat on unrelated multi-package features with balanced order, stable regression checks and the same neutral baseline.
- [ ] Run multiple conversations on one WebSocket using separate streams.
- [ ] Fork a response chain to explore alternatives without resending the shared context.

## Measure the results

Compare equivalent tasks at the same model, effort, and speed. Track time from submission to first visible text and first tool activity, time from tool completion to the next model output, and total task time. Report median and 95th-percentile latency alongside cache hits, cost, and task success. Keep local transport benchmarks separate from live model timings.
