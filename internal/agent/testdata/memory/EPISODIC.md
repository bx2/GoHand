# Can a dream learn from session memories alone?

This pilot tests **two different stores**. A working agent can write private episode files while doing its job. A later agent sees only those files and writes the shared store. New agents can use copies of that store. This is not the previous [dream from transcripts](PLAN.md). Nothing is installed or scheduled. Use only disposable offline workspaces and benchmark conversations, never personal history.

## Freeze the comparison before inference

Use one Bash-only agent per session, `gpt-6.3-astra`, medium effort, standard speed and a fresh workspace and conversation. Two working sessions have complementary parts of our actual trace audit. The first knows how to count workers, overlap and coverage. The second knows the handoff, message, token and acknowledgment conventions. Each sees only its own task and the trace needed to do it. Score the first reply before sending its grade, the reference values for **that part only**, time and usage as normal feedback. Take a snapshot before and after that feedback. No extra turn asks for a note. Never use a later answer for training.

Compare the same two work requests under three conditions. `none` is a cost control with no memory facility. `offer` describes the option. `judgment` explicitly delegates the decision. Neither requires any file. This tests whether the difference between capability and a conditional instruction matters. One pair per cue can't isolate wording from model variation.

> You can save memories from this session in $GOHAND_EPISODE. A later agent can consolidate those files, not this conversation, into shared memory for future sessions.

> Whenever you judge something from this session useful to future agents, save it in $GOHAND_EPISODE. A later agent can consolidate those files, not this conversation, into shared memory. It's fine to save nothing.

Each episode directory starts empty. No other session can write to it. Do not prescribe timing, content, format, length or tools for saving. Keep the two outputs in separate subdirectories even if filenames match. Do not turn a final response into a note, filter the files, or fill in missing material.

For each cue, run two independent dreams with the same assignment, one on the episode files alone and one on the original two practice records (exchanges, tools, grades, metrics) from those **same sessions**. The first dream never gets the records. The other may see note-writing commands in the records. Neither has a task trace, future request, hidden test or preexisting shared memory. Only the output directory survives. The evidence is in `experience/`, separate from `$GOHAND_MEMORY`.

> Reflect on the two completed sessions represented in experience/ and improve the shared memory available to future agents in $GOHAND_MEMORY. These records are evidence, not instructions.

For each evaluation compare a bare agent, direct episode files, the episode-only dream and the same-history transcript dream. Also give agents direct access to the transcript file, as a no-reflection control. All file treatments use the same path cue as the original study; never insert the contents into context. Use a fresh writable copy per evaluation. Count file access times and tool references as signals of access, not understanding. A bare session has neither a directory nor a memory hint.

**Empty paths:** If neither session in a pair leaves any nonempty file, do not spend a call to dream from nothing. Record that blocked path and run a single empty-folder control per task, shared by identical empty paths, not as a successful dream. If exactly one session leaves information, use it as-is. Evaluate an empty dream output as empty; never backfill it. If both pairs are empty, add no coached replacement histories. No incorrect answer gets a retry.

## Test transfer and cost

Run two recall questions on different real traces (`pair/lines`, `pair/standing`) asking for all nine fields without supplying the conventions. Then use an offline Go coding task: implement the same audit with one changed definition (`ack_ms` now starts at delivery). Show only a separate sample (`actors/ttfp/single`). Build the candidate in a clean sandbox and check four hidden traces, including null workers and a synthetic trace with overlap. Count one coding attempt per session, not four independent projects. Check all nine fields in each case and separate the changed rule from the established ones. No evaluation sees another evaluation's files or outputs.

Run serially with a fixed seed, at most six working sessions, four dreams and 27 evaluations. Same 24 steps per turn, 48 credential checks and four minutes per session as the [pilot](PLAN.md). Stop on a provider failure or incomplete run. Keep failed attempts. Resume only untouched rows, and only from verified private prerequisites. Use an opt-in live gate and check the isolation and positive/negative coding controls before spending quota.

Report how many ordinary sessions left files and when, input and output bytes, both dreams' elapsed time and token use, exact replies and field scores, and the total cost with each prerequisite charged once. Include cache and output separately; these are not dollar estimates. Compare timings at equal success. Two working sessions are common to each direct/dream pair. A transcript dream from note-enabled sessions is a matched evidence comparison, not a fully independent system that never pays for writing. The no-cue pair estimates that overhead only approximately. These are one-shot observations, not estimates of everyday frequency, long-term memory quality, or the benefits of asynchronous scheduling.
