package session

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"gohand/internal/model"
	"gohand/internal/obj"
)

// A wire request isn't necessarily the same as transcript.json. In particular
// it may have a deadline, resolved images, or sanitized provider fields. Keep
// only what changed since the preceding request, never transport headers.
type Recorder struct {
	previous []string
	settings string
}

func digest(v any) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(obj.Compact(v)))) }
func (r *Recorder) Request(home string, body Event) Event {
	key := "input"
	if _, ok := body["messages"]; ok {
		key = "messages"
	}
	items := body.Objects(key)
	base := body.Without(key)
	settings := digest(base)
	hashes := make([]string, len(items))
	prefix := 0
	for i, it := range items {
		hashes[i] = digest(it)
		if i == prefix && i < len(r.previous) && hashes[i] == r.previous[i] {
			prefix++
		}
	}
	entry := Event{"key": key, "prefix": prefix, "tail": model.SnapshotImages(home, items[prefix:]), "sha256": digest(body)}
	if settings != r.settings {
		entry["settings"] = base
	}
	r.settings = settings
	r.previous = hashes
	return entry
}

type TraceEntry struct {
	Turn, Prefix, Length int
	Hash, Status         string
	body                 Event
}

func (t TraceEntry) Body() Event    { return t.body }
func (t TraceEntry) Verified() bool { return digest(t.body) == t.Hash }

// WalkTrace only needs to retain one request at a time, even for long sessions.
func (s Session) WalkTrace(fn func(TraceEntry)) (int, error) {
	var last TraceEntry
	var settings Event
	var items []Event
	edits := 0
	err := visit(s.Path, func(e Event) {
		switch e.String("type") {
		case "context_edit":
			edits++
		case "trace_request":
			if last.body != nil {
				fn(last)
			}
			if next := e.Get("settings"); next != nil {
				settings = next
			}
			n := e.Int("prefix")
			items = append(slices.Clip(items[:min(max(n, 0), len(items))]), model.RestoreTraceImages(s.Path, e.Objects("tail"))...)
			if items == nil {
				items = []Event{}
			}
			last = TraceEntry{e.Int("turn"), n, len(items), e.String("sha256"), "no response", settings.With(Event{e.String("key"): items})}
		case "trace_response":
			last.Status = e.String("status")
		}
	})
	if last.body != nil {
		fn(last)
	}
	return edits, err
}
