package agent

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestRetireWorkers(t *testing.T) {
	for _, change := range []string{"rewind", "provider", "endpoint", "auth", "keyEnv"} {
		t.Run(change, func(t *testing.T) {
			a, _ := conversation(t, nil)
			defer a.Close()
			if err := a.EnableActors(3); err != nil {
				t.Fatal(err)
			}
			if err := a.EnablePrivateLines(); err != nil {
				t.Fatal(err)
			}
			tools := obj.Compact(a.tools)
			started := make(chan struct{})
			teamProvider(t, a, func(ctx context.Context, _ Item, task string, results map[string]string) []Item {
				switch task {
				case "root":
					if results["job"] == "" {
						return []Item{agentCall("bash", "job", Item{"command": "sleep 30", "background": true})}
					}
				case "active":
					close(started)
					<-ctx.Done()
				}
				return []Item{say("old report")}
			})
			submit(t, a, "root")
			team := a.team
			ids := a.standingIDs
			finished := team.children[0]
			a.MessageWorker(t.Context(), ids[0], "finish")
			select {
			case <-finished.run.done:
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not finish")
			}
			a.MessageWorker(t.Context(), ids[1], "active")
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not start")
			}
			a.post(ids[1], Item{"message": "old message"}, nil)
			user := a.Queue(Message{Text: "keep"})
			shell := a.QueueShell(ShellOutput{Command: "keep"})
			team.mu.Lock()
			var job *backgroundJob
			for _, j := range team.jobs {
				job = j
			}
			team.mu.Unlock()
			if job == nil {
				t.Fatal("missing job")
			}
			if change == "rewind" {
				if err := a.Rewind(0); err != nil {
					t.Fatal(err)
				}
			} else {
				c := a.Config
				switch change {
				case "auth":
					c.Auth = "api_key"
				case "keyEnv":
					c.KeyEnv = "OTHER_KEY"
				case "provider":
					c.Provider = config.Chat
				default:
					c.Base = "https://other.invalid/v1"
				}
				if err := a.SelectModel(c); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-job.done:
			default:
				t.Fatal("job not joined")
			}
			if a.team != team || len(a.Workers()) != 0 || len(team.jobs) != 0 || a.Session.State.Workers != a.WorkerUsage() || a.Session.State.Workers.Calls == 0 {
				t.Fatal("team not retired or charges lost", a.Workers(), a.Session.State.Workers)
			}
			if q := a.TakePending(); len(q) != 2 || q[0].ID != user.ID || q[1].ID != shell.ID || a.hasPending() {
				t.Fatal("retirement leaked mail or removed terminal input", q)
			}
			if obj.Compact(a.tools) != tools || len(a.standingIDs) != 0 {
				t.Fatal("standby tools not restored")
			}
			if err := a.prepareStandbys(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(a.Workers()) != len(ids) {
				t.Fatal(a.Workers())
			}
			for _, id := range ids {
				if strings.Contains(obj.Compact(a.tools), id) || !strings.Contains(a.MessageWorker(t.Context(), id, "resume"), "unknown") {
					t.Fatal("stale worker", id)
				}
			}
			for _, j := range team.children {
				if j.worker.Config.Auth != a.Config.Auth || j.worker.Config.KeyEnv != a.Config.KeyEnv || j.worker.Config.Base != a.Config.Base || j.worker.Config.Provider != a.Config.Provider || !strings.Contains(obj.Compact(a.tools), j.id) {
					t.Fatal("incorrect replacement standby", j.id)
				}
			}
		})
	}
}

func TestKeepWorkersOnRejectedChangesAndSameEndpoint(t *testing.T) {
	a, _ := conversation(t, nil, []Item{say("ok")})
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "root")
	id := a.standingIDs[0]
	a.post(id, Item{"message": "keep"}, nil)
	if err := a.Rewind(2); err == nil {
		t.Fatal("invalid rewind accepted")
	}
	c := a.Config
	bad := math.NaN()
	c.MaxCost = &bad
	c.Provider = config.Chat
	if err := a.SelectModel(c); err == nil {
		t.Fatal("invalid config accepted")
	}
	c = a.Config
	if err := c.SetModel("other-model"); err != nil {
		t.Fatal(err)
	}
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	if w := a.Workers(); len(w) != 1 || w[0].String("id") != id || !a.hasDirectMessage() {
		t.Fatal("lost standby or mail", w)
	}
}

func TestExternalRewindRetiresWorkers(t *testing.T) {
	a, req := conversation(t, nil, []Item{say("old root")}, []Item{say("discarded report")}, []Item{say("new root")})
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "old task")
	id := a.standingIDs[0]
	a.MessageWorker(t.Context(), id, "old assignment")
	a.Drain(t.Context())
	if !a.hasPending() {
		t.Fatal("missing report")
	}
	b, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Rewind(0); err != nil {
		t.Fatal(err)
	}
	if got := a.MessageWorker(t.Context(), id, "resume"); !strings.Contains(got, "rewound") {
		t.Fatal(got)
	}
	submit(t, a, "new task")
	if len(*req) != 3 || strings.Contains(obj.Compact((*req)[2]), "discarded report") || a.standingIDs[0] == id {
		t.Fatal("discarded context survived external rewind")
	}
}

func TestPinCurrentWalletKeepsWorkers(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	t.Setenv("OPENAI_API_KEY", "work")
	c, err := config.New(a.Config.Dir, true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	if err := a.prepareStandbys(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := a.standingIDs[0]
	a.post(id, Item{"message": "keep"}, nil)
	c.Auth = "api_key"
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	if w := a.Workers(); len(w) != 1 || w[0].String("id") != id || !a.hasDirectMessage() {
		t.Fatal("pinning the active wallet discarded a worker or mail", w)
	}
	// Signing in now would change the automatic choice. The retained worker
	// must still resolve the original key, both in memory and on disk.
	if err := files.WriteJSON(config.Path("auth.json"), auth.Store{
		Active: "plan", Accounts: map[string]*auth.Account{"plan": {Plan: true, Refresh: "refresh"}},
	}); err != nil {
		t.Fatal(err)
	}
	worker := a.team.children[0].worker
	saved, err := worker.Session.Config()
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []config.Config{worker.Config, saved} {
		if cfg.Auth != "api_key" {
			t.Fatal("worker did not pin the original key")
		}
		key, kind, err := auth.Token(t.Context(), cfg, "")
		if err != nil || kind != "api_key" || key != "work" {
			t.Fatal("retained worker lost its original billing key", kind, err)
		}
	}
	c.Auth = "chatgpt"
	if err := c.SetModel(c.Model); err != nil {
		t.Fatal(err)
	}
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	if len(a.Workers()) != 0 || a.hasDirectMessage() {
		t.Fatal("changing the payer kept old workers or mail")
	}
}
