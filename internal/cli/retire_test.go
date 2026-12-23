package cli

import (
	"os"
	"testing"
	"time"

	"gohand/internal/termui"
)

func TestRetireWorkerView(t *testing.T) {
	for _, change := range []string{"rewind", "endpoint"} {
		t.Run(change, func(t *testing.T) {
			u := sessionApp(t, "http://127.0.0.1:1")
			defer u.closeAgent()
			for len(u.events) < cap(u.events) {
				u.events <- event{}
			}
			sent := make(chan struct{})
			go func() {
				u.a.Notify("agent_progress", Item{"id": "old", "status": "running"})
				u.a.Notify("job_end", Item{"job_id": "old"})
				close(sent)
			}()
			select {
			case <-sent:
			case <-time.After(time.Second):
				t.Fatal("worker blocked by full UI queue")
			}
			u.agents = []Item{{"id": "old"}}
			u.jobs = []string{"old"}
			if change == "rewind" {
				if err := os.MkdirAll(u.s.File(".checkpoints"), 0700); err != nil {
					t.Fatal(err)
				}
				saveTurn(t, u.s, "first")
				u.rewind()
				u.key(termui.Enter)
				u.key(termui.Enter)
			} else {
				c := u.c
				u.useModel(c)
				if len(u.agents) == 0 {
					t.Fatal("lost same-endpoint worker")
				}
				u.view = &workerView{id: "old"}
				c.Base = "https://other.invalid/v1"
				if err := u.a.SelectModel(c); err != nil {
					t.Fatal(err)
				}
				u.useModel(c)
			}
			if u.view != nil || len(u.agents)+len(u.jobs)+len(u.takeWorkerEvents()) != 0 {
				t.Fatal("stale worker state")
			}
		})
	}
}
