package agent

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestTranscriptDigests(t *testing.T) {
	items := []Item{model.User(config.Responses, []Item{model.Input("<input>\\\n & π")}), say("ok"), call("c", "pwd")}
	for n := 0; n <= len(items); n++ {
		for count := -1; count <= len(items)+1; count++ {
			raw, d, err := transcriptEncoding{}.encode(items[:n], count)
			want, _ := obj.JSON(Item{"items": items[:n]}, " ")
			if err != nil || !bytes.Equal(raw, want) || d.full != fingerprint(items[:n]) {
				t.Fatalf("n=%d count=%d: %s vs %s (%v)", n, count, raw, want, err)
			}
			if count > 0 && count <= n && d.prefix != fingerprint(items[:count]) {
				t.Fatal("wrong prefix")
			}
		}
	}
}

func TestTranscriptPrefixReuse(t *testing.T) {
	nested := Item{"value": "<one> & π"}
	items := []Item{{"unknown": []any{nested, []any{}, Item{}}}}
	var prev transcriptEncoding
	check := func(count int) {
		t.Helper()
		unchanged := bytes.Clone(prev.formatted)
		raw, next, err := prev.encode(items, count)
		want, _ := obj.JSON(Item{"items": items}, " ")
		if err != nil || !bytes.Equal(raw, want) || next.full != fingerprint(items) || next.prefix != fingerprint(items[:count]) {
			t.Fatalf("count=%d: %s vs %s (%v)", count, raw, want, err)
		}
		if !bytes.Equal(prev.formatted, unchanged) || len(next.formatted) == 0 {
			t.Fatal("modified the staged transcript or failed to cache the new one")
		}
		prev = next
	}
	check(1)
	items = append(items, call("c", "pwd"), model.ToolResult(config.Responses, "c", "first"))
	check(1) // previous full input
	items[2] = model.ToolResult(config.Responses, "c", "second")
	check(1) // previous measured prefix
	items = append(items, say("new tail"))
	check(3)
	nested["value"] = "<two> & π"
	check(3) // same length, changed nested map
	items = items[:3]
	check(3)
	nested["value"] = make(chan int)
	if _, _, err := prev.encode(items, 3); err == nil {
		t.Fatal("cached bytes hid an invalid input")
	}
}

func TestTranscriptCachesLargePrefixOnResume(t *testing.T) {
	items := []Item{say(strings.Repeat("x", 3<<20)), say("next")}
	raw, d, err := transcriptEncoding{}.encode(items, 1)
	if err != nil {
		t.Fatal(err)
	}
	prefix := d.matchingPrefix(fingerprint(items[:1]))
	if len(prefix) == 0 || !bytes.HasPrefix(raw, prefix) || cap(d.formatted) > transcriptCacheLimit {
		t.Fatalf("%d-byte transcript: cached prefix length %d, capacity %d", len(raw), len(prefix), cap(d.formatted))
	}
}

func TestTranscriptCacheLimit(t *testing.T) {
	items := []Item{say("head"), say(strings.Repeat("x", transcriptCacheLimit))}
	_, d, err := transcriptEncoding{}.encode(items, 1)
	if err != nil || d.formatted != nil || d.full != fingerprint(items) {
		t.Fatal("oversized transcript retained or misencoded", err)
	}
}

func blockRecoveryWrite(t *testing.T, s session.Session) func() {
	t.Helper()
	// Interrupt publication after transcript.json, before .last-good.json.
	path := s.File(session.RecoveryFile)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".old", path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTranscriptRecoveryWriteRetry(t *testing.T) {
	s := session.Session{Path: t.TempDir()}
	c := config.Config{Provider: config.Responses}
	tr := transcript{items: []Item{say("accepted")}}
	if err := tr.persist(s, c, nil); err != nil {
		t.Fatal(err)
	}
	s.State.Hash, s.State.Count = tr.hash, len(tr.items)
	old := tr.encoded.full
	restore := blockRecoveryWrite(t, s)
	tr.items = append(tr.items, say("next"))
	if err := tr.persist(s, c, nil); err == nil || tr.encoded.full != old || tr.hash != s.State.Hash {
		t.Fatal("published a failed save", err)
	}
	restore()
	if restored, err := readTranscript(s); err != nil || restored.hash != s.State.Hash {
		t.Fatal("restart lost the previous checkpoint", err)
	}
	if err := tr.persist(s, c, nil); err != nil {
		t.Fatal(err)
	}
	want, _ := obj.JSON(Item{"items": tr.items}, " ")
	for _, name := range []string{session.TranscriptFile, session.RecoveryFile} {
		if got, err := os.ReadFile(s.File(name)); err != nil || !bytes.Equal(got, want) || tr.hash != sum(got) {
			t.Fatalf("%s after retry: %s (%v)", name, got, err)
		}
	}
}

func TestTranscriptFileVersionInvalidatesDigests(t *testing.T) {
	a, _ := conversation(t, nil)
	a.items = []Item{say("before")}
	if err := a.save("running"); err != nil {
		t.Fatal(err)
	}
	path := a.Session.File(session.TranscriptFile)
	old := a.inputFingerprint()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, bytes.Replace(raw, []byte("before"), []byte("edited"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	a.reload("mid-turn")
	if !a.Session.State.Pending || a.inputFingerprint() == old {
		t.Fatal("ignored edit")
	}
}

func TestTranscriptMirrorOnlyOnAcceptance(t *testing.T) {
	s := session.Session{Path: t.TempDir()}
	c := config.Config{Provider: config.Responses}
	tr := transcript{items: []Item{say("original")}}
	if err := tr.persist(s, c, nil); err != nil {
		t.Fatal(err)
	}
	s.State.Hash, s.State.Pending = tr.hash, true
	tr.items = []Item{say("pending")}
	if err := tr.persist(s, c, nil); err != nil {
		t.Fatal(err)
	}
	if good, err := readRecovery(s); err != nil || good.hash != s.State.Hash {
		t.Fatal("pending edit replaced recovery", err)
	}
	// The editable file already contains the accepted input. Only recovery
	// needs publishing while the checkpoint still names the previous hash.
	version := tr.version
	s.State.Pending = false
	if err := tr.persist(s, c, nil); err != nil {
		t.Fatal(err)
	}
	if good, err := readRecovery(s); err != nil || good.hash != tr.hash || !version.Matches(s.File(session.TranscriptFile)) {
		t.Fatal("failed recovery-only publication", err)
	}
}
