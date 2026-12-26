# GoHand roadmap

- [ ] **Better context compaction.** Shipped `/trim`: it shortens long older tool results locally and runs before summarizing automatically. Keeping recent messages intact [improved accuracy but showed no clear speedup in a pilot](internal/agent/testdata/compaction/README.md); test whether `session_search` helps agents recover missing details on longer tasks.
- [ ] **Background compaction.** Start summarizing before the context window fills so work can continue. Keep messages and tool results that arrive while the summary runs.
- [ ] **Automatic tool-result masking.** Compare replacing older tool results with short markers against `/trim`, which keeps the beginning and end. Measure tokens saved and whether agents recover the right details with `session_search`.
- [ ] **Cheaper conversation forks.** Check whether providers let subagents reuse the parent’s context without resending the full conversation.
