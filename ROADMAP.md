# GoHand roadmap

- [x] **Benchmark session search.** In a [longer-history pilot](internal/agent/testdata/compaction/recovery.md), search restored both missing edits after trimming and all four after summarizing.
- [x] **Background compaction.** [Opt in](docs/configuration.md#start-compaction-in-the-background) to start compaction early while preserving new messages and tool results.
- [x] **Evaluate automatic tool-result masking.** [Keep trimming first](internal/agent/testdata/compaction/masking.md). Masking reduced initial input but required more searches and took longer at the same accuracy.
- [ ] **Cheaper conversation forks.** Check whether providers let subagents reuse the parent’s context without resending the full conversation.
