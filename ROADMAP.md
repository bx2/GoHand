# GoHand roadmap

- [ ] **Better context compaction.** Keeping recent messages intact [improved accuracy but showed no clear speedup in a pilot](internal/agent/testdata/compaction/README.md). Test whether agents can quickly recover missing details from older tool results on longer tasks.
- [ ] **Cheaper conversation forks.** Check whether providers let subagents reuse the parent’s context without resending the full conversation.
