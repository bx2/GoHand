package agent

import (
	"testing"

	"gohand/internal/obj"
	"gohand/internal/session"
)

func TestTraceAcrossAlternatingWriters(t *testing.T) {
	for _, rewind := range []bool{false, true} {
		a, req := conversation(t, nil, []Item{say("first reply")}, []Item{say("second reply")}, []Item{say("third reply")})
		a.EnableTracing()
		submit(t, a, "first")
		other, err := New(a.Session, a.Config)
		if err != nil {
			t.Fatal(err)
		}
		other.EnableTracing()
		other.Terminal = true
		other.Config.Model = "different-model"
		submit(t, other, "second")
		if rewind {
			if err := other.Rewind(1); err != nil {
				t.Fatal(err)
			}
		}
		submit(t, a, "third")
		seen := 0
		_, err = a.Session.WalkTrace(func(e session.TraceEntry) {
			if !e.Verified() || obj.Compact(e.Body()) != obj.Compact((*req)[seen]) {
				t.Errorf("request %d failed verification: replayed model %s, sent %s", seen+1, e.Body().String("model"), (*req)[seen].String("model"))
			}
			seen++
		})
		if err != nil || seen != 3 {
			t.Fatal(seen, err)
		}
	}
}
