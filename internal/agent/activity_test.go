package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
)

func activityEvents(t *testing.T, a *Agent) []Item {
	t.Helper()
	if err := a.ActivityError(); err != nil {
		t.Fatal(err)
	}
	events, err := a.Session.Events()
	if err != nil {
		t.Fatal(err)
	}
	var result []Item
	for _, e := range events {
		if e["type"] != "agent_activity" {
			continue
		}
		if _, err := time.Parse(time.RFC3339Nano, e.String("timestamp")); err != nil {
			t.Fatal(err)
		}
		if len(e.Pick("message", "task", "text", "command", "args", "result", "turn")) != 0 || strings.Contains(obj.Compact(e), "secret-") {
			t.Fatal("unexpected activity payload", e)
		}
		result = append(result, e)
	}
	return result
}

func TestActivityReceiptPaths(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	if err := a.prepareStandbys(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := a.Workers()[0].String("id")
	teamProvider(t, a, func(_ context.Context, _ Item, task string, _ map[string]string) []Item {
		return []Item{say("secret-reply")}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for i := range 2 {
		a.MessageWorker(ctx, id, "secret-same")
		a.Drain(ctx)
		if i == 0 {
			for _, id := range []string{"wait", "again"} {
				if err := a.tool(ctx, model.Call{ID: id, Name: "wait_agent", Args: Item{}}, 1, true); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// The second report is queued for an idle parent, not a new inference.
	if a.Session.State.Calls != 2 || len(a.Session.Prompts()) != 0 {
		t.Fatal("unexpected root turn")
	}
	before := activityEvents(t, a)
	if before[len(before)-1]["event"] != "queued" || before[len(before)-1]["kind"] != "report" {
		t.Fatal(before)
	}
	submit(t, a, "root request")
	events := activityEvents(t, a)
	seen, runs := map[string]bool{}, map[string]bool{}
	var paths []string
	for _, e := range events {
		msg, run := e.String("message_id"), e.String("run_id")
		switch e["event"] {
		case "queued":
			if _, ok := seen[msg]; ok || msg == "" {
				t.Fatal("duplicate message", e)
			}
			seen[msg] = false
			if e["kind"] == "send_message" && (e["from"] != "user" || e["to"] != id) {
				t.Fatal(e)
			}
			if e["kind"] == "report" && (!runs[run] || e["from"] != id || e["to"] != "root") {
				t.Fatal(e)
			}
		case "received":
			if consumed, ok := seen[msg]; !ok || consumed || e["delay_us"] == nil || e.Int("delay_us") < 0 {
				t.Fatal("unmatched receipt", e)
			}
			seen[msg] = true
			paths = append(paths, e.String("via"))
		case "worker_started":
			if _, ok := runs[run]; ok || run == "" {
				t.Fatal("run ID reused", e)
			}
			runs[run] = false
		case "worker_finished":
			if finished, ok := runs[run]; !ok || finished || e.Int("duration_us") <= 0 {
				t.Fatal(e)
			}
			runs[run] = true
		}
	}
	if len(runs) != 2 || len(seen) != 4 || !slices.Equal(paths, []string{"first", "wait", "context", "context"}) {
		t.Fatal(events)
	}
	s, err := session.Open(a.Session.Path)
	if err != nil || s.State.Calls != 3 || s.State.Workers.Calls != 2 || !slices.Equal(s.Prompts(), []string{"root request"}) {
		t.Fatal(s.State, err)
	}
}

func TestActivitySteerAndFallback(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	a.post("peer", Item{"message": "secret-now"}, nil)
	a.steered(1)
	a.post("peer", Item{"message": "secret-now"}, nil)
	a.requeue(2)
	a.deliverMail()
	e := activityEvents(t, a)
	if len(e) != 4 || e[1]["via"] != "steer" || e[3]["via"] != "context" || e[0]["message_id"] != e[1]["message_id"] || e[2]["message_id"] != e[3]["message_id"] || e[0]["message_id"] == e[2]["message_id"] {
		t.Fatal(e)
	}
}
