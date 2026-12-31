package agent

import (
	"strconv"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/session"
)

// Each batch advances the measured input to the entire previous transcript.
// Restart the chain periodically to keep the workload near 1 MiB.
func BenchmarkPersistAppend(b *testing.B) {
	s := session.Session{Path: b.TempDir()}
	c := config.Config{Provider: config.Responses}
	var history []Item
	for i := range 128 {
		id := strconv.Itoa(i)
		history = append(history, call(id, "pwd"), model.ToolResult(c.Provider, id, strings.Repeat("sample output. \n", 512)))
	}
	var tr transcript
	i := 0
	for b.Loop() {
		if i%32 == 0 {
			tr = transcript{items: history}
		}
		s.State.Count = len(tr.items)
		id := strconv.Itoa(128 + i)
		tr.items = append(tr.items, call(id, "pwd"), model.ToolResult(c.Provider, id, "ok"))
		if err := tr.persist(s, c, nil); err != nil {
			b.Fatal(err)
		}
		s.State.Hash = tr.hash
		i++
	}
}

func BenchmarkEncodeAppendAfterResume(b *testing.B) {
	items := []Item{say(strings.Repeat("x", 3<<20)), say("next")}
	_, prev, err := transcriptEncoding{}.encode(items[:1], 1)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := prev.encode(items, 1); err != nil {
			b.Fatal(err)
		}
	}
}
