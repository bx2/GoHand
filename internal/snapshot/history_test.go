package snapshot

import (
	"slices"
	"testing"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestSnapshotsCountOnlyPrimaryPrompts(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.Create(c, true, "instructions")
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind string, data session.Event) {
		t.Helper()
		if err := s.Append(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(label string) {
		add("user", session.Event{"text": label})
		add("user", session.Event{"queued": true})
		add("user", session.Event{"context_only": true})
		add("snapshot", session.Event{"label": label, "before": "x", "after": "y"})
	}
	turn("first")
	turn("removed files only")
	add("undo", session.Event{"index": 1})
	turn("removed turn")
	add("rewind", session.Event{"index": 2, "users": 2})
	turn("replacement")
	want := []Pair{{Before: "x", After: "y", Label: "first", User: 0}, {Before: "x", After: "y", Label: "replacement", User: 2}}
	if got := Entries(s); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
