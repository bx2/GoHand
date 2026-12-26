package agent

import (
	"context"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/model"
)

const maskMarker = "[Older tool output masked. Use session_search to recover details.]"

// Apply the same cut, eligibility and archive path as /trim. The paired
// experiment changes only what replaces a long result, not which ones qualify.
func maskForPilot(ctx context.Context, a *Agent) bool {
	_, _, _, keep := a.Config.Budgets()
	p := prepare(a.items, keep)
	if p == nil {
		return false
	}
	items, n := trimToolOutputs(a.items, p)
	if n == 0 {
		return false
	}
	for i, it := range items[:len(items)-len(p.kept)] {
		// These fixtures use plain Responses outputs only.
		if it.String("type") == "function_call_output" && it.String("output") != a.items[i].String("output") {
			items[i] = it.With(Item{"output": maskMarker})
		}
	}
	return a.commitContext(ctx, a.tokens(), a.hash, items, Item{"method": "mask", "masked_results": n}, "masking", "no reduction")
}

func TestMaskingHistory(t *testing.T) {
	for _, m := range migrations {
		for _, split := range []bool{false, true} {
			items := recoveryHistory(t, m, split)
			a := recoveryAgent(t, config.Config{Provider: config.Responses}, items, true)
			_, _, _, keep := a.Config.Budgets()
			p := prepare(items, keep)
			before := fingerprint(items)
			if !maskForPilot(t.Context(), a) || len(model.Open(a.items)) != 0 || len(a.items) != len(items) || fingerprint(items) != before || fingerprint(a.items[len(items)-len(p.kept):]) != fingerprint(p.kept) {
				t.Fatal("mask changed source history, pairs or suffix", m.name)
			}
			masked := 0
			for _, it := range a.items {
				if it.String("output") == maskMarker {
					masked++
				}
				if strings.Contains(it.String("output"), m.legacy) {
					t.Fatal("legacy evidence still visible")
				}
			}
			if masked != 7 || maskForPilot(t.Context(), a) {
				t.Fatal("unexpected mask count", masked)
			}
			if !returnedLegacy(a.agentTool(t.Context(), "session_search", Item{"query": m.legacy}), m.legacy) {
				t.Fatal("lost original report")
			}
		}
	}
}
