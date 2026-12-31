package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

// transcript owns the editable context, its disk baseline and unsaved recovery
// inputs. Its hash tracks the last file seen, even for an unaccepted edit;
// Session.State.Hash is the version recorded by the last checkpoint.
type transcript struct {
	items, recoveryInputs []Item
	accepted              []Item // full context accepted just before a mid-turn edit
	saved, bytes          int
	replayEnd             int // expected end of the interrupted batch in transcript.json
	hash                  string
	previousPoint         rewindBase
	version               files.Version
	encoded               transcriptEncoding
}

var errBadTranscript = errors.New(`expected {"items": [ {...}, ... ]}`)

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func fingerprint(v any) string {
	raw, _ := obj.JSON(v, "")
	return sum(bytes.TrimSuffix(raw, []byte("\n")))
}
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

func readTranscript(s session.Session) (transcript, error) {
	raw, err := os.ReadFile(s.File(session.TranscriptFile))
	if errors.Is(err, os.ErrNotExist) && s.State.Hash == "" {
		return transcript{items: []Item{}}, nil
	}
	if err != nil {
		return transcript{}, err
	}
	hash := sum(raw)
	items, err := parse(raw)
	if err != nil || s.State.Hash != "" && hash != s.State.Hash {
		// Compare an offline edit with the last known context, never with the history.
		good, readErr := readRecovery(s)
		if readErr != nil && err != nil {
			return transcript{}, fmt.Errorf("transcript.json: %w", err)
		}
		return good, readErr
	}
	return transcript{items: items, saved: len(items), bytes: len(raw), hash: hash}, nil
}

func readRecovery(s session.Session) (transcript, error) {
	raw, err := os.ReadFile(s.File(session.RecoveryFile))
	if err != nil {
		return transcript{}, err
	}
	items, err := parse(raw)
	if err != nil {
		return transcript{}, err
	}
	return transcript{items: items, saved: len(items), bytes: len(raw), hash: sum(raw)}, nil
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

func (t *transcript) recoveryContext(s session.Session) ([]Item, error) {
	if t.accepted != nil {
		return t.accepted, nil
	}
	good, err := readRecovery(s)
	if errors.Is(err, os.ErrNotExist) && s.State.Hash == "" {
		return []Item{}, nil // An edit can precede the very first prompt.
	}
	return good.items, err
}

// Keep at most one formatted transcript per agent, including spare capacity.
// A staged provider switch can share it, so never append into the cached bytes.
const (
	transcriptCacheLimit = 4 << 20
	transcriptArrayEnd   = "\n ]"
)

type transcriptEncoding struct {
	count        int
	prefix, full string // compact JSON hashes used for token accounting
	formatted    []byte // through the last item, without the closing array/object
	split        int    // end of the measured prefix in formatted
}

func (d *transcriptEncoding) dropFormatting() {
	d.formatted, d.split = nil, 0
}

// A new tool batch normally extends the previous full input. Additional inputs
// before the next request can instead share just the measured prefix.
func (prev transcriptEncoding) matchingPrefix(hash string) []byte {
	switch hash {
	case prev.full:
		return prev.formatted
	case prev.prefix:
		return prev.formatted[:prev.split]
	}
	return nil
}

// The compact arrays share everything before the first closing bracket.
// Fork there to hash both the measured input and its extension in one pass.
func transcriptHashes(first, tail []byte) (prefix, full string) {
	if tail == nil {
		full = sum(first)
		return full, full
	}
	h := sha256.New()
	h.Write(first[:len(first)-1])
	if c, ok := h.(hash.Cloner); ok {
		if p, err := c.Clone(); err == nil {
			p.Write([]byte("]"))
			prefix = fmt.Sprintf("%x", p.Sum(nil))
		}
	}
	if prefix == "" { // Older FIPS implementations may not support Clone.
		prefix = sum(first)
	}
	h.Write([]byte(","))
	h.Write(tail[1:])
	return prefix, fmt.Sprintf("%x", h.Sum(nil))
}

func (prev transcriptEncoding) encode(items []Item, count int) ([]byte, transcriptEncoding, error) {
	d := transcriptEncoding{count: count}
	first := items
	var tail []byte
	if count > 0 && count < len(items) {
		first = items[:count]
		data, err := obj.JSON(items[count:], "")
		if err != nil {
			return nil, d, err
		}
		tail = bytes.TrimSuffix(data, []byte("\n"))
	}

	// Re-encode even on a hit: an item or any nested value may have changed.
	// Size the validation buffer to double as the output on ordinary appends.
	var out bytes.Buffer
	if prev.formatted != nil {
		out.Grow(min(transcriptCacheLimit, len(prev.formatted)+2*len(tail)+len(transcriptArrayEnd+"\n}\n")))
	}
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(first); err != nil {
		return nil, d, err
	}
	data := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
	firstHash, full := transcriptHashes(data, tail)
	d.full = full
	if count == len(first) {
		d.prefix = firstHash
	}

	if cached := prev.matchingPrefix(firstHash); cached != nil {
		out.Reset()
		out.Write(cached)
	} else {
		out = bytes.Buffer{}
		out.WriteString("{\n \"items\": ")
		if err := json.Indent(&out, data, " ", " "); err != nil {
			return nil, d, err
		}
		if len(first) > 0 {
			out.Truncate(out.Len() - len(transcriptArrayEnd))
		}
	}
	if tail != nil {
		d.split = out.Len()
		if err := json.Indent(&out, tail, " ", " "); err != nil {
			return nil, d, err
		}
		out.Bytes()[d.split] = ',' // replace the tail's opening bracket
	} else if len(first) > 0 {
		out.WriteString(transcriptArrayEnd)
	}
	out.WriteString("\n}\n")
	raw := out.Bytes()
	if len(items) > 0 && len(raw) <= transcriptCacheLimit {
		// json.Indent can reserve more than the cache limit even when
		// the formatted transcript fits. Release the spare capacity.
		if cap(raw) > transcriptCacheLimit {
			raw = make([]byte, out.Len())
			copy(raw, out.Bytes())
		}
		d.formatted = raw[:len(raw)-len(transcriptArrayEnd+"\n}\n")]
	} else {
		d.dropFormatting()
	}
	return raw, d, nil
}

func (t *transcript) inputFingerprint() string {
	if len(t.items) == t.saved && t.encoded.full != "" {
		return t.encoded.full
	}
	return fingerprint(t.items)
}

// A rewind can supply its own last accepted context (including an empty one).
// Otherwise retain newly accepted work and any subsequent user inputs.
func (t *transcript) persist(s session.Session, c config.Config, fallback []Item) error {
	items := model.Capture(c, s.Path, t.items)
	raw, encoded, err := t.encoded.encode(items, s.State.Count)
	if err != nil {
		return err
	}
	hash := sum(raw)
	// The first checkpoint must make even an empty rollback context explicit:
	// a manual trim can save a pending edit before any prompt arrives.
	if fallback == nil && s.State.Pending && (s.State.Hash == "" || t.accepted != nil || len(t.recoveryInputs) > 0) {
		previous, err := t.recoveryContext(s)
		if err != nil {
			return fmt.Errorf("saving inputs for transcript recovery: %w", err)
		}
		fallback = append(previous, t.recoveryInputs...)
	}
	var mirror string
	if fallback == nil && !s.State.Pending && hash != s.State.Hash {
		mirror = s.File(session.RecoveryFile)
	}
	if hash != t.hash {
		t.version, err = files.WriteVersion(s.File(session.TranscriptFile), mirror, raw)
	} else if mirror != "" {
		err = files.Write(mirror, raw)
	}
	if err == nil && fallback != nil {
		err = files.WriteJSON(s.File(session.RecoveryFile), Item{"items": fallback})
	}
	if err != nil {
		return err
	}
	t.items, t.recoveryInputs, t.accepted = items, nil, nil
	t.replayEnd = 0
	t.hash, t.saved, t.bytes = hash, len(items), len(raw)
	t.encoded = encoded
	return nil
}

// A completed response accepts the saved input, not any output or steering
// messages appended while it was running.
func (a *Agent) saveAcceptedInput() error {
	return files.WriteJSON(a.Session.File(session.RecoveryFile), Item{"items": a.items[:a.saved]})
}

func (a *Agent) save(status string) error {
	if a.issue != nil {
		return a.issue
	}
	if err := a.transcript.persist(a.Session, a.Config, nil); err != nil {
		return err
	}
	a.Session.State.Hash = a.hash
	return a.saveStatus(status)
}

func (a *Agent) saveStatus(status string) error {
	a.syncWorkers()
	a.Session.Status = status
	return a.Session.Append("checkpoint", Item{"state": a.Session.State, "status": status})
}

func textSize(items []Item) (int, int) {
	stripped := slices.Clone(items)
	images := 0
	for i, it := range items {
		key := model.ImagePartsKey(it)
		parts := slices.Clone(it.Objects(key))
		for j, p := range parts {
			switch p.String("type") {
			case "image", "image_url", "input_image":
				images++
				parts[j] = p.Pick("type")
			}
		}
		if parts != nil {
			stripped[i] = it.With(Item{key: parts})
		}
	}
	return utf8.RuneCountInString(obj.Spaced(stripped)), images
}

func (a *Agent) reload(when string) {
	if edit := a.reloadEdit(when); edit != nil {
		a.event("context_edit", edit)
	}
}

func (a *Agent) reloadEdit(when string) Item {
	path := a.Session.File(session.TranscriptFile)
	version := files.FileVersion(path)
	if version != (files.Version{}) && a.version == version {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	a.version = version
	hash := sum(raw)
	if hash == a.hash {
		return nil
	}
	a.hash = hash
	a.encoded = transcriptEncoding{}
	next, err := parse(raw)
	if err != nil {
		a.notes = append(a.notes, fmt.Sprintf("[harness] transcript.json was edited but could not be loaded (%s); the previous transcript is used.", err))
		return nil
	}
	n := min(a.saved, len(a.items))
	old, tail := a.items[:n], a.items[n:]
	k := len(next)
	if !a.Session.State.Pending && len(tail) != 0 {
		// The provider accepted this prefix (possibly itself an edit),
		// and the tools have finished. The disk fallback can predate both.
		a.accepted = model.Capture(a.Config, a.Session.Path, a.items)
		a.recoveryInputs = nil // already included in the accepted prefix
		// The primary may have been published before its recovery mirror.
		// Match the entire journal at its recorded position, not just call IDs.
		if end := a.replayEnd; end >= len(tail) && end <= k && fingerprint(next[end-len(tail):end]) == fingerprint(tail) {
			tail = nil
		}
	}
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
	return d
}

func (a *Agent) revert(e *model.Failure) bool {
	good, err := readRecovery(a.Session)
	if err != nil {
		return false
	}
	a.encoded = transcriptEncoding{}
	a.items = good.items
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
