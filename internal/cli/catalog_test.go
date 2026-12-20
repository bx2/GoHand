package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
)

func TestPlanCatalogDiscovery(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	store := auth.Store{Active: "fixture", Accounts: map[string]*auth.Account{
		"fixture": {Access: "fixture-access", Refresh: "fixture-refresh", Plan: true, Expires: float64(time.Now().Add(time.Hour).Unix())},
	}}
	if err := files.WriteJSON(config.Path("auth.json"), store); err != nil {
		t.Fatal(err)
	}
	var requests, responses atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			var body Item
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				http.Error(w, "invalid request", 400)
				return
			}
			n := responses.Add(1)
			if (n == 1) != (len(body.Objects("tools")) == 0) {
				t.Error("expected a summary before the first normal response")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"status":"completed","id":"r%d","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":90000,"output_tokens":2}}`, n)
			return
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer fixture-access" {
			t.Error("unexpected discovery request")
			http.Error(w, "bad request", 400)
			return
		}
		if requests.Add(1) > 1 {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprint(w, `{"models":[{"slug":"gpt-6.3-astra","visibility":"list","context_window":360000},{"slug":"new-model","context_length":555555}]}`)
	}))
	defer srv.Close()
	url, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	http.DefaultTransport = fixtureTransport{url}
	defer func() { http.DefaultTransport = previous }()
	u := screenApp(t)
	u.ctx, u.events = t.Context(), make(chan event, 8)
	u.opts = options{dir: t.TempDir(), flags: Item{"model": config.PersistentModel}, settings: Item{}}
	c, err := u.opts.resolved(u.s)
	if err != nil {
		t.Fatal(err)
	}
	// Keep this fixture small: a 360K window minus the reserve leaves 10K.
	c.Steering = false
	c.Compaction = Item{"reserve_tokens": 350000, "keep_recent_tokens": 1}
	u.a, err = u.opts.start(u.s, c)
	if err != nil {
		t.Fatal(err)
	}
	u.c, u.s = c, u.a.Session
	if err := u.a.AddContext(strings.Repeat("older ", 10000)); err != nil {
		t.Fatal(err)
	}
	u.a.Notify = u.observe
	u.a.Start(u.ctx)
	if u.a.Config.Window != 0 {
		t.Fatal("expected cold cache")
	}
	if result := u.a.Submit(u.ctx, agent.Message{Text: "current question"}, false); !result.OK() {
		t.Fatal(result)
	}
	if u.a.Config.Window != 360000 || u.c.Window != u.a.Config.Window || responses.Load() != 2 {
		t.Fatalf("agent=%d UI=%d response calls=%d", u.a.Config.Window, u.c.Window, responses.Load())
	}
	if !strings.Contains(ansi.Strip(u.footer()), "25%/360k") {
		t.Fatal(u.footer())
	}
	if got := config.Window("new-model"); got != 555555 {
		t.Fatal(got)
	}
	if err = u.c.SetModel("new-model"); err != nil || u.c.Window != 555555 {
		t.Fatal(u.c.Window, err)
	}
	c, err = u.opts.resolved(u.s)
	if err != nil || c.Window != 360000 {
		t.Fatal(c.Window, err)
	}
	u.a.RefreshModels(u.ctx)
	if u.a.ApplyCatalog(u.ctx, true) || requests.Load() != 1 {
		t.Fatal("refetched a fresh catalog")
	}
	if err := files.Update(config.Path("models.json"), func(data Item) error {
		data["plan_fetched"] = time.Now().Add(-25 * time.Hour).Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	u.a.RefreshModels(u.ctx)
	if u.a.ApplyCatalog(u.ctx, true) || u.a.Config.Window != 360000 || requests.Load() != 2 || config.Window(config.PersistentModel) != 360000 {
		t.Fatal("failed refresh should preserve the last known window")
	}
	u.a.Config.Auth = "api_key"
	u.a.RefreshModels(u.ctx)
	if u.a.ApplyCatalog(u.ctx, true) || requests.Load() != 2 {
		t.Fatal("unexpected automatic lookup for an API key")
	}
}
