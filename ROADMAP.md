# GoHand roadmap

- [x] **Benchmark session search.** In a [longer-history pilot](internal/agent/testdata/compaction/recovery.md), search restored both missing edits after trimming and all four after summarizing.
- [x] **Background compaction.** [Opt in](docs/configuration.md#start-compaction-in-the-background) to start compaction early while preserving new messages and tool results.
- [ ] **Automatic tool-result masking.** Compare replacing older tool results with short markers against `/trim`, which keeps the beginning and end. Measure tokens saved and whether agents recover the right details with `session_search`.
- [ ] **Cheaper conversation forks.** Check whether providers let subagents reuse the parent’s context without resending the full conversation.
