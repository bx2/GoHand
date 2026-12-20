package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/session"
)

func TestMissingUsageRemainsUnknown(t *testing.T) {
	for _, provider := range []string{config.Chat, config.Responses} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if provider == config.Chat {
					fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
				} else {
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`)
				}
			}))
			defer srv.Close()
			o := options{dir: t.TempDir(), print: true, json: true, task: "first", settings: Item{"max_cost_usd": 1.0}, flags: Item{"auth": "none", "provider": provider, "api_base": srv.URL, "model": config.DefaultModel}}
			f, err := os.CreateTemp(t.TempDir(), "result")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			stdout := os.Stdout
			os.Stdout = f
			defer func() { os.Stdout = stdout }()
			if code := headless(t.Context(), o); code != 0 {
				t.Fatal(code)
			}
			raw, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			var result Item
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil {
				t.Fatal(err)
			}
			last := result.Get("usage").Get("last_response")
			if !result.Get("usage").Bool("missing_cache") || last.Bool("cache_reported") || last.Int("first_text_ms") < 1 || last.Int("duration_ms") < last.Int("first_text_ms") {
				t.Errorf("last response: %v", last)
			}
			if cost, ok := result.Get("usage")["cost_usd"]; !ok || cost != nil {
				t.Errorf("JSON cost=%v", cost)
			}
			s := session.List(o.dir, false)[0]
			if cfg, err := s.Config(); err != nil || cfg.MaxCost == nil || *cfg.MaxCost != 1 {
				t.Fatal("fixture did not save its cap", err)
			}
			if s.State.Known {
				t.Errorf("known session cost %v", s.State.Cost)
			}
			if got := statsByModel(t); !strings.Contains(got, "unpriced") {
				t.Errorf("stats: %s", got)
			}
			o.id, o.flags, o.task = s.ID, nil, "next"
			if code := headless(t.Context(), o); code == 0 || calls.Load() != 1 {
				t.Fatalf("resumed request escaped budget: code=%d calls=%d", code, calls.Load())
			}
		})
	}
}

func TestNoUnmeteredTitleWithBudget(t *testing.T) {
	calls := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	limit := 1.0
	u.c.MaxCost = &limit
	u.a.Config.MaxCost = &limit
	u.opts.settings["session_titles"] = "auto"
	if err := u.s.Append("user", Item{"text": "saved"}); err != nil {
		t.Fatal(err)
	}
	u.s.State.Known = false
	u.autoTitle()
	if u.titling != "" {
		select {
		case <-calls:
			t.Fatal("unmetered title request after unknown cost")
		case <-time.After(2 * time.Second):
			t.Fatal("started unmetered title generation")
		}
	}
}
