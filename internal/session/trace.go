package session

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"gohand/internal/files"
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

// A trace's wire hash identifies the reconstructed request, not the delta
// stored here. Publish the delta before its marker; if storage is unavailable
// retain the original inline event so diagnostic logging cannot lose a turn.
func (s Session) storeTrace(e Event) Event {
	dir := s.File("traces")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return e
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return e
	}
	data, err := obj.JSON(e, "")
	if err != nil {
		return e
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	path := filepath.Join(dir, hash+".json")
	if err := files.Write(path, data); err != nil {
		return e
	}
	return Event{"sha256": e.String("sha256"), "payload_sha256": hash}
}

var traceDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s Session) tracePayload(hash string) (Event, error) {
	dir := s.File("traces")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !traceDigest.MatchString(hash) {
		return nil, fmt.Errorf("invalid trace payload reference")
	}
	path := filepath.Join(dir, hash+".json")
	info, err = os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid trace payload file %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
		return nil, fmt.Errorf("trace payload %s has changed", path)
	}
	var payload Event
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// Only explicit event and trace readers need the bodies. Metadata, timeline
// and fork readers never follow a payload reference.
func (s Session) visitEvents(fn func(Event)) error {
	var readErr error
	err := visit(s.Path, func(e Event) {
		if readErr != nil {
			return
		}
		if e["type"] == "trace_request" && e["payload_sha256"] != nil {
			payload, err := s.tracePayload(e.String("payload_sha256"))
			if err != nil {
				readErr = fmt.Errorf("reading request trace: %w", err)
				return
			}
			e = payload.With(e.Without("payload_sha256"))
		}
		fn(e)
	})
	if readErr != nil {
		return readErr
	}
	return err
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
	err := s.visitEvents(func(e Event) {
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
