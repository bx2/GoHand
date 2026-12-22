# Can a GoHand session benefit from earlier work?

The baseline is one fresh, Bash-only GoHand conversation. Cross four executors with five memory conditions. Keep production defaults and personal sessions out of the experiment. No scripted roles, review policy, recall, or note format. Use the same `gpt-6.3-astra` root, medium effort, standard speed, ChatGPT sign-in, offline disposable shell and answer format. Run serially. Report worker overrides if any.

## What changes

Executors: `solo` has only Bash; `parallel` adds the parallel shell tool; `auto` also offers the five ordinary agent tools; `requested` adds just a request to use at least one subagent. These last two measure availability and prompted use separately. Report actual worker activity; do not silently relabel unused workers as a team. No asynchronous actors or private calls.

Memory: `none` has no directory or memory prompt. `empty` gets a new directory each time. `notes` carries the directory agents maintain during practice. `dream` gets a directory built by a separate reflection session from the no-memory practice transcripts and feedback. `both` starts the same reflection process with the notes and transcripts of the notes condition. Dreams are always single-agent, Bash only. A dream gets no future tasks or grader code. Each evaluation mounts a fresh writable copy of the assigned snapshot; evaluation writes never feed another test. This tests where experience came from, not a read-only tool restriction. The only memory cue is its location, persistence and purpose. No automatic context injection.

## Trial sequence

For each executor, do two practice audits on different completed settings traces from the [actor study](../replay/ACTORS.md). After each answer freeze its score and return the correct result, time and usage as feedback in the same conversation. No instruction to reflect or save. Give `empty` and `notes` the same initial practice execution, then reset only `empty` for practice two. Reuse the two no-memory practices for `dream`, and both notes practices for `both`. Apply one dream per history after both sessions, not after each task. Save the original snapshot as well as the result. Reusing the same practice runs is a paired comparison, not more independent samples.

Evaluate each executor × memory pair on three unseen tasks, with a new session, workspace and cache key per attempt. One is another audit with the same definitions, one changes definitions on a different trace, and one is an unrelated historical CLI fix. The audits use the published follow-up pair, not the practice traces. The CLI starts from the original code before TTFP and uses the existing visible and held-back checks without warmup history. Freeze inputs, grading, schedules and resource limits before inference. No retrying bad solutions. The live runner uses 24 model steps per turn, at most 48 credential checks per session including workers, four minutes for work including any feedback, and one request and stream retry each. A seeded shuffle (42) within each block starts with the bare baseline in the first block.

## Outcomes

Score the first submitted answer. Require exact integer values for all audit fields, a completed run within the limit and an unchanged input. Also report per-field accuracy to distinguish arithmetic and scope mistakes from total failures. A CLI pass requires both test sets. Record actual subagent starts separately from the answer grade. Compare matched tasks only; report changes of definition and transfer to code separately. Do not equate solving an audit of past communication with coordinating better.

Measure root reply and all-work-settled time, model calls, tools, workers, messages, model input, cached input and output, including workers exactly once. Record preparation including feedback and dreams separately and charge each strategy its full prerequisite cost once, even when trials share a prefix. Also give actual campaign usage counting each physical run once. Exclude fixture setup and external grading. Never convert subscription tokens into dollars. Directory snapshots record changes. Reset access times on restored files before each trial and inspect them before hashing the output. Changed access times and shell references are proxies, not evidence that the model applied a lesson. Keep raw text and commands out of published measurements.

This is a pilot with one sample per cell per task, not a ranking. A missed memory read, empty store or missed delegation is a result, not a reason to rerun. No current/personal session material is input.
