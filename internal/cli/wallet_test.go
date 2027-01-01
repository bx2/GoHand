package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/termui"
)

func seedWalletPlan(t *testing.T, granted bool) {
	t.Helper()
	account := &auth.Account{Plan: granted, Refresh: "refresh", Access: "subscription", Expires: float64(time.Now().Add(time.Hour).Unix())}
	if err := files.WriteJSON(config.Path("auth.json"), auth.Store{Active: "test", Accounts: map[string]*auth.Account{"test": account}}); err != nil {
		t.Fatal(err)
	}
}

func TestWalletPicker(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("WORK_KEY", "work")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer subscription":
			fmt.Fprint(w, `{"models":[{"slug":"shared"},{"slug":"plan-only"}]}`)
		case "Bearer work":
			fmt.Fprint(w, `{"data":[{"id":"shared"},{"id":"api-only"}]}`)
		default:
			t.Error("wrong catalog credential")
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	http.DefaultTransport = fixtureTransport{target}
	defer func() { http.DefaultTransport = old }()
	u := sessionApp(t, config.OpenAI)
	seedWalletPlan(t, true)
	c := u.c
	c.Auth, c.KeyEnv = "api_key", "WORK_KEY"
	c.ModelOptions = Item{"codex:shared": Item{"context_window": 128000}, "openai:shared": Item{"context_window": 256000}}
	if err := c.SetModel("shared"); err != nil {
		t.Fatal(err)
	}
	if err := u.a.Update(c); err != nil {
		t.Fatal(err)
	}
	u.useModel(c)
	if err := u.a.AddContext("prior conversation"); err != nil {
		t.Fatal(err)
	}
	stale, err := agent.New(u.a.Session, c)
	if err != nil {
		t.Fatal(err)
	}
	picker := func(current string) {
		t.Helper()
		u.submit("/model")
		finishModelRefresh(t, u)
		if u.panel == nil || len(u.panel.Choices) != 4 || u.panel.Choices[u.panel.Index].Label != current {
			t.Fatalf("want current %s, got %+v", current, u.panel)
		}
		want := map[string]bool{"codex:shared": true, "codex:plan-only": true, "openai:shared": true, "openai:api-only": true}
		for _, row := range u.panel.Choices {
			delete(want, row.Label)
		}
		if len(want) != 0 {
			t.Fatal("missing catalog rows", want)
		}
	}
	picker("openai:shared")
	for i, row := range u.panel.Choices {
		if row.Label == "codex:shared" {
			u.panel.Complete(i, row.Label)
			break
		}
	}
	if u.c.Auth != "chatgpt" || u.c.Window != 128000 || !strings.Contains(u.flash, "codex:shared") {
		t.Fatal(u.c.Auth, u.c.Window, u.flash)
	}
	if err := stale.AddContext("stale"); err == nil {
		t.Fatal("stale writer accepted after wallet switch")
	}
	picker("codex:shared")
	u.key(termui.Enter)
	if u.c.Auth != "chatgpt" {
		t.Fatal("Enter changed the payer")
	}
	u.open(u.a.Session, false, false)
	if u.c.Auth != "chatgpt" {
		t.Fatal("lost plan pin on resume")
	}
	u.submit("/model openai:shared")
	saved, err := u.s.Config()
	if err != nil || saved.Auth != "api_key" || saved.KeyEnv != "WORK_KEY" || saved.Window != 256000 {
		t.Fatal(saved.Auth, saved.KeyEnv, saved.Window, err)
	}
	seedWalletPlan(t, false)
	u.submit("/model")
	finishModelRefresh(t, u)
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "openai:api-only" {
		t.Fatalf("ungranted plan listed: %+v", u.panel)
	}
}

func TestMissingWalletDoesNotSwitch(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	u := sessionApp(t, config.OpenAI)
	seedWalletPlan(t, true)
	u.submit("/model codex:" + config.DefaultModel)
	if u.c.Auth != "chatgpt" {
		t.Fatal("could not select plan")
	}
	u.log = nil
	u.submit("/model openai:" + config.PersistentModel)
	saved, err := u.s.Config()
	if err != nil || saved.Auth != "chatgpt" || u.c.Auth != "chatgpt" || saved.Model != config.DefaultModel || len(u.log) == 0 || u.log[len(u.log)-1]["type"] != "error" {
		t.Fatal("missing key was not rejected", err, u.log)
	}
}

func TestUnboundKeyDoesNotOfferPickerLoop(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	u := sessionApp(t, config.OpenAI)
	if err := auth.SetKey("UNBOUND_KEY", "work"); err != nil {
		t.Fatal(err)
	}
	u.submit("/model")
	if u.panel == nil || !strings.Contains(u.panel.Subtitle, "--api-key-env") {
		t.Fatal("missing guidance", u.panel)
	}
	for _, row := range u.panel.Choices {
		if row.Hint == "/model" {
			t.Fatal("offered picker without a wallet")
		}
	}
}

func TestBareModelKeepsPlanOnResume(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "personal")
	u := sessionApp(t, config.OpenAI)
	seedWalletPlan(t, true)
	setAutoWallet(t, u, "OPENAI_API_KEY")
	u.agents = []Item{{"id": "active"}}
	u.jobs = []string{"running"}
	u.submit("/model " + config.PersistentModel)
	if len(u.agents) != 1 || len(u.jobs) != 1 {
		t.Fatal("pinning Codex cleared the worker or job view")
	}
	seedWalletPlan(t, false)
	saved, err := u.s.Config()
	if err != nil || saved.Auth != "chatgpt" || saved.Model != config.PersistentModel || auth.Problem(saved) == nil {
		t.Fatal("bare model did not keep its original payer", err, saved.Auth)
	}
}

func finishModelRefresh(t *testing.T, u *app) {
	t.Helper()
	if u.busy() || u.panel == nil {
		t.Fatal("picker did not open immediately")
	}
	timeout := time.After(5 * time.Second)
	for len(u.modelRefresh) > 0 {
		select {
		case e := <-u.events:
			if e.done != nil {
				e.done()
			}
		case <-timeout:
			t.Fatal("model refresh stalled")
		}
	}
}

func TestPickerStaleWhileRefreshing(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		fmt.Fprint(w, `{"data":[{"id":"alpha"},{"id":"beta"},{"id":"gamma"}]}`)
	}))
	defer server.Close()
	u := sessionApp(t, server.URL)
	path := modelListPath(auth.Store{}.CatalogKey(u.c))
	if err := files.WriteJSON(path, modelList{time.Now().Add(-25 * time.Hour), []string{"beta", "gamma"}}); err != nil {
		close(release)
		t.Fatal(err)
	}
	u.submit("/model")
	if u.busy() || u.panel == nil || len(u.panel.Choices) != 2 || len(u.modelRefresh) != 1 {
		close(release)
		t.Fatal("expected usable stale picker", u.panel)
	}
	u.key(termui.Esc)
	u.submit("/model")
	u.key("a")
	u.key(termui.Down)
	close(release)
	finishModelRefresh(t, u)
	if u.panel.Input.Text != "a" || len(u.panel.Choices) != 3 || u.panel.Index != 2 {
		t.Fatal("lost filter or selection", u.panel)
	}
	u.key(termui.Esc)
	u.submit("/model")
	if len(u.modelRefresh) != 0 || len(u.panel.Choices) != 3 {
		t.Fatal("fresh cache not reused", u.panel)
	}
}
