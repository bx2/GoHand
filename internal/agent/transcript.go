package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
)

func sum(b []byte) string      { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func fingerprint(v any) string { return sum([]byte(obj.Compact(v))) }
func parse(raw []byte) ([]Item, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		var wrapper struct {
			Items json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return nil, err
		}
		raw = wrapper.Items
	}
	var items []Item
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil || slices.ContainsFunc(items, func(i Item) bool { return i == nil }) {
		return nil, errBadTranscript
	}
	return items, nil
}

func (a *Agent) loadTranscript() error {
	path := a.Session.File("transcript.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && a.Session.State.Hash == "" {
		a.items = []Item{}
		a.recoveryInputs = nil
		a.saved, a.bytes, a.hash = 0, 0, ""
		return nil
	}
	if err != nil {
		return err
	}
	hash := sum(raw)
	items, e := parse(raw)
	if e != nil || a.Session.State.Hash != "" && hash != a.Session.State.Hash {
		// Compare an offline edit with the last known context, never with the history.
		if good, readErr := os.ReadFile(a.Session.File(".last-good.json")); readErr == nil {
			if older, parseErr := parse(good); parseErr == nil {
				raw, items, e, hash = good, older, nil, sum(good)
			}
		}
	}
	if e != nil {
		return fmt.Errorf("transcript.json: %w", e)
	}
	a.items = items
	a.recoveryInputs = nil
	a.saved = len(items)
	a.bytes = len(raw)
	a.hash = hash
	return nil
}

// A provider can reject an edit after more user input arrives. Keep those
// messages on both sides of the rollback boundary, never the unverified edit,
// generated reminders or incomplete tool calls.
func (a *Agent) appendUser(parts []Item) {
	input := model.User(a.Config.Provider, parts)
	if len(parts) > 1 { // Snapshot attachments once for both transcripts.
		input = model.Capture(a.Config, a.Session.Path, []Item{input})[0]
	}
	// Queued input can arrive just before compaction marks an edit pending.
	a.recoveryInputs = append(a.recoveryInputs, input)
	a.items = append(a.items, input)
}

func (a *Agent) recoveryContext() ([]Item, error) {
	raw, err := os.ReadFile(a.Session.File(".last-good.json"))
	if errors.Is(err, os.ErrNotExist) {
		return []Item{}, nil // An edit can precede the very first prompt.
	}
	if err != nil {
		return nil, err
	}
	return parse(raw)
}

func (a *Agent) saveRecoveryInputs() error {
	items, err := a.recoveryContext()
	if err != nil {
		return err
	}
	return files.WriteJSON(a.Session.File(".last-good.json"), Item{"items": append(items, a.recoveryInputs...)})
}

func (a *Agent) save(status string) error {
	if a.issue != nil {
		return a.issue
	}
	a.items = model.Capture(a.Config, a.Session.Path, a.items)
	raw, err := obj.JSON(Item{"items": a.items}, " ")
	if err != nil {
		return err
	}
	hash := sum(raw)
	if hash != a.hash {
		if err = files.Write(a.Session.File("transcript.json"), raw); err != nil {
			return err
		}
	}
	if a.Session.State.Pending && len(a.recoveryInputs) > 0 {
		if err = a.saveRecoveryInputs(); err != nil {
			return fmt.Errorf("saving inputs for transcript recovery: %w", err)
		}
	} else if !a.Session.State.Pending && hash != a.Session.State.Hash {
		if err = files.Write(a.Session.File(".last-good.json"), raw); err != nil {
			return err
		}
	}
	a.recoveryInputs = nil
	a.hash = hash
	a.Session.State.Hash = hash
	a.Session.Status = status
	a.bytes = len(raw)
	a.saved = len(a.items)
	return a.Session.Append("checkpoint", Item{"state": a.Session.State, "status": status})
}

func textSize(items []Item) (int, int) {
	stripped := slices.Clone(items)
	images := 0
	for i, it := range items {
		parts := slices.Clone(it.Objects("content"))
		for j, p := range parts {
			switch p.String("type") {
			case "image", "image_url", "input_image":
				images++
				parts[j] = p.Pick("type")
			}
		}
		if parts != nil {
			stripped[i] = it.With(Item{"content": parts})
		}
	}
	return utf8.RuneCountInString(obj.Spaced(stripped)), images
}

func (a *Agent) reload(when string) {
	raw, err := os.ReadFile(a.Session.File("transcript.json"))
	if err != nil {
		return
	}
	hash := sum(raw)
	if hash == a.hash {
		return
	}
	a.hash = hash
	next, err := parse(raw)
	if err != nil {
		a.notes = append(a.notes, fmt.Sprintf("[harness] transcript.json was edited but could not be loaded (%s); the previous transcript is used.", err))
		return
	}
	n := min(a.saved, len(a.items))
	old, tail := a.items[:n], a.items[n:]
	k := len(next)
	a.items = append(next, tail...)
	a.Session.State.Pending = true
	suffix := ""
	if len(tail) != 0 {
		suffix = fmt.Sprintf("; the %d items of the current turn were appended after them", len(tail))
	}
	a.notes = append(a.notes, fmt.Sprintf("[harness] loaded your edited transcript.json (%d -> %d items%s).", n, k, suffix))
	b, bi := textSize(old)
	after, ai := textSize(next)
	tokens := a.Estimate
	if tokens == 0 {
		tokens = a.Session.State.Context
	}
	d := Item{"when": when, "before": n, "after": k, "bytes_before": a.bytes, "bytes_after": len(raw), "tokens_before": nil, "tokens_after_est": nil, "images_before": bi, "images_after": ai, "viewed": nil}
	if tokens > 0 && b > 0 {
		a.Estimate = int(math.RoundToEven(float64(max(0, tokens-1500*bi))*float64(after)/float64(b))) + 1500*ai
		d["tokens_before"] = tokens
		d["tokens_after_est"] = a.Estimate
	}
	if when != "between turns" && ai > bi && k >= n && strings.HasPrefix(obj.Compact(next), strings.TrimSuffix(obj.Compact(old), "]")) {
		d["viewed"] = model.Viewed(next[n:])
	}
	a.event("context_edit", d)
}

func (a *Agent) revert(e *model.Failure) bool {
	raw, err := os.ReadFile(a.Session.File(".last-good.json"))
	if err != nil {
		return false
	}
	items, err := parse(raw)
	if err != nil {
		return false
	}
	a.items = items
	reason := "stream validation"
	if e.Status != 200 {
		reason = fmt.Sprintf("HTTP %d", e.Status)
	}
	msg := obj.Clip(e.Body, 1500)
	a.note("[harness] the API rejected your edited transcript (" + reason + "); the last accepted transcript was restored. Error: " + msg)
	a.record("transcript_revert", Item{"error": msg})
	a.Session.State.Pending = false
	return true
}
