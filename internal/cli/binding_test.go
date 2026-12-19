package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func TestLoginAndSecondWriterKeepSessionProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "reply"}}}}})
	}))
	defer server.Close()
	for _, first := range []string{"prompt", "login"} {
		t.Run(first, func(t *testing.T) {
			t.Setenv("OPENAI_API_KEY", "")
			t.Setenv("OPENROUTER_API_KEY", "")
			u := sessionApp(t, server.URL)
			writer, err := agent.New(u.s, u.c)
			if err != nil {
				t.Fatal(err)
			}
			if first == "prompt" {
				if result := writer.Submit(t.Context(), agent.Message{Text: "already started"}, false); !result.OK() {
					t.Fatal(result)
				}
			}
			path := u.s.File("transcript.json")
			before := files.Text(path)
			router := services[2]
			msg, err := router.save("unit-test-key", true)
			if err != nil {
				t.Fatal(err)
			}
			u.connected(router, msg, nil)
			cfg, err := u.s.Config()
			if err != nil {
				t.Fatal(err)
			}
			if first == "prompt" {
				if cfg.Provider != config.Responses || cfg.Base != server.URL || files.Text(path) != before || u.c.Provider != config.Responses {
					t.Fatalf("login rebound a started session to %s; rewrote transcript=%t", cfg.Provider, files.Text(path) != before)
				}
				return
			}
			if cfg.Provider != config.Chat || u.c.Provider != config.Chat {
				t.Fatal("login did not switch empty session")
			}
			current := files.Text(path)
			if err := writer.AddContext("from stale Responses writer"); err == nil || files.Text(path) != current {
				t.Errorf("stale writer modified %s transcript: %s", cfg.Provider, files.Text(path))
			}
			if err := writer.Update(writer.Config); err == nil {
				t.Error("stale writer reset the provider")
			}
			if err := u.a.AddContext("new owner's context"); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestModelPreferenceStaysWithEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, provider, base, model string
		save                        bool
	}{
		{"provider override", config.Chat, config.OpenRouter, "vendor/other", false},
		{"endpoint override", config.Responses, "http://127.0.0.1:1/v1", "custom-only", false},
		{"same endpoint", config.Responses, config.OpenAI + "/", config.PersistentModel, true},
		{"other terminal changed default", config.Responses, config.OpenAI, config.PersistentModel, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := sessionApp(t, tc.base)
			u.opts.settings["model"] = config.DefaultModel
			if err := config.Save(u.opts.settings); err != nil {
				t.Fatal(err)
			}
			u.opts.flags["provider"] = tc.provider
			u.open(session.Session{}, false, true)
			if u.c.Base != tc.base || u.c.Provider != tc.provider {
				t.Fatal("wrong active endpoint", u.c.Base, u.c.Provider)
			}
			want := config.DefaultModel
			if tc.save {
				want = tc.model
			}
			if tc.name == "other terminal changed default" {
				if err := services[2].defaults(); err != nil {
					t.Fatal(err)
				}
				want = config.RouterModel
			}
			u.submit("/model " + tc.model)
			saved, err := u.s.Config()
			if err != nil || saved.Model != tc.model || u.c.Model != tc.model {
				t.Fatal(saved.Model, u.c.Model, err)
			}
			settings, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := config.New(u.c.Dir, true, settings, nil)
			if err != nil || fresh.Model != want {
				t.Errorf("next startup: %s %s %s, expected %s: %v", fresh.Provider, fresh.Base, fresh.Model, want, err)
			}
			if !tc.save && (u.opts.flags["model"] == tc.model || u.opts.settings["model"] == tc.model) {
				t.Error("model leaked into /new")
			}
		})
	}
}
