package agent

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gohand/internal/files"
)

func TestReloadUpdatesRunningWorker(t *testing.T) {
	t.Setenv("GOHAND_TEST_VARIABLE", "visible")
	a, _ := conversation(t, nil)
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	teamProvider(t, a, func(ctx context.Context, _ Item, task string, results map[string]string) []Item {
		if task == "root" || results["check"] != "" {
			return []Item{say("done")}
		}
		close(started)
		select {
		case <-release:
			return []Item{call("check", `printf %s "${GOHAND_TEST_VARIABLE-hidden}" > worker-env`)}
		case <-ctx.Done():
			return nil
		}
	})
	submit(t, a, "root")
	id := a.standingIDs[0]
	if got := a.MessageWorker(t.Context(), id, "check environment"); got != "Started "+id {
		t.Fatal(got)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	if err := a.Reload(Item{"max_cost_usd": 0, "shell_environment_policy": Item{"exclude": []string{"GOHAND_TEST_VARIABLE"}}}, "updated"); err != nil {
		t.Fatal(err)
	}
	close(release)
	a.Drain(t.Context())
	if got := files.Text(filepath.Join(a.Config.Dir, "worker-env")); got != "hidden" {
		t.Errorf("worker command saw %q, want hidden", got)
	}
	if w := a.Workers()[0]; w["status"] != "stopped_max_cost" || w.Get("usage").Int("model_calls") != 1 {
		t.Errorf("worker did not stop after the in-flight call: %v", w)
	}
}

func TestReloadLimitsAnotherWriterAndItsStandby(t *testing.T) {
	a, requests := conversation(t, nil, []Item{say("ready")}, []Item{say("over budget")}, []Item{say("over budget")})
	defer a.Close()
	if err := a.EnableActors(1); err != nil {
		t.Fatal(err)
	}
	submit(t, a, "root")
	other, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Reload(Item{"max_cost_usd": 0}, "updated"); err != nil {
		t.Fatal(err)
	}
	id := a.standingIDs[0]
	if got := a.MessageWorker(t.Context(), id, "check budget"); got != "Started "+id {
		t.Fatal(got)
	}
	a.Drain(t.Context())
	if w := a.Workers()[0]; w["status"] != "stopped_max_cost" || len(*requests) != 1 {
		t.Errorf("standby: %v, requests: %d", w, len(*requests))
	}
	if out := a.Submit(t.Context(), Message{Text: "check budget"}, false); out.Status != "stopped_max_cost" || len(*requests) != 1 {
		t.Errorf("root: %+v, requests: %d", out, len(*requests))
	}
}

func TestModelChangePreservesReloadedPolicy(t *testing.T) {
	a, _ := conversation(t, nil)
	defer a.Close()
	other, err := New(a.Session, a.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Reload(Item{"max_cost_usd": 0, "shell_environment_policy": Item{"inherit": "none"}}, "updated"); err != nil {
		t.Fatal(err)
	}
	c := a.Config
	if err := c.SetModel("other-model"); err != nil {
		t.Fatal(err)
	}
	if err := a.SelectModel(c); err != nil {
		t.Fatal(err)
	}
	saved, err := a.Session.Config()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Model != c.Model || saved.MaxCost == nil || *saved.MaxCost != 0 || saved.Shell == nil || saved.Shell.Inherit != "none" {
		t.Fatal("model change overwrote another terminal's policy")
	}
}
