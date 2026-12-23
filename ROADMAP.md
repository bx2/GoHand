# GoHand roadmap

- [ ] **Better context compaction.** Shipped `/trim`: it shortens long older tool results locally and runs before summarizing automatically. Keeping recent messages intact [improved accuracy but showed no clear speedup in a pilot](internal/agent/testdata/compaction/README.md); still test whether agents recover details lost to trimming on longer tasks.
- [ ] **Cheaper conversation forks.** Check whether providers let subagents reuse the parent’s context without resending the full conversation.
