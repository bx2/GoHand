package agent

import (
	"bytes"
	"gohand/internal/config"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
	"os"
	"testing"
)

func TestTranscriptDigests(t *testing.T) {
	items := []Item{model.User(config.Responses, []Item{model.Input("<input>\\\n & π")}), say("ok"), call("c", "pwd")}
	for n := 0; n <= len(items); n++ {
		for count := -1; count <= len(items)+1; count++ {
			raw, d, err := encodeTranscript(items[:n], count)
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
