package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/session"
)

func TestWalletAndSecondWriterKeepSessionProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Item{"status": "completed", "output": []Item{{"type": "message", "role": "assistant", "content": []Item{{"type": "output_text", "text": "reply"}}}}})
	}))
	defer server.Close()
	for _, first := range []string{"prompt", "wallet"} {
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
			u.walletChanged(services[2].save("unit-test-key", false))
			cfg, err := u.s.Config()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider != config.Responses || cfg.Base != server.URL || files.Text(path) != before || u.c.Provider != config.Responses {
				t.Fatalf("saving a wallet rebound the session to %s; rewrote transcript=%t", cfg.Provider, files.Text(path) != before)
			}
			u.submit("/model openrouter:vendor/model")
			cfg, err = u.s.Config()
			if err != nil || cfg.Provider != config.Chat || u.c.Provider != config.Chat {
				t.Fatal("explicit selection did not switch session", err)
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

func TestModelSwitchIsSessionOnly(t *testing.T) {
	for _, tc := range []struct {
		name, provider, base, model string
	}{
		{"provider override", config.Chat, config.OpenRouter, "vendor/other"},
		{"endpoint override", config.Responses, "http://127.0.0.1:1/v1", "custom-only"},
		{"same endpoint", config.Responses, config.OpenAI + "/", config.PersistentModel},
		{"other terminal changed default", config.Responses, config.OpenAI, config.PersistentModel},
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
			if u.opts.flags["model"] == tc.model || u.opts.settings["model"] != config.DefaultModel {
				t.Error("model leaked into /new")
			}
		})
	}
}

func TestNewAfterModelSwitchKeepsStartupOverride(t *testing.T) {
	u := sessionApp(t, config.OpenAI)
	u.opts.flags["model"] = "startup-model"
	u.open(session.Session{}, false, true)
	u.submit("/model " + config.PersistentModel)
	if u.c.Model != config.PersistentModel {
		t.Fatal(u.c.Model)
	}
	u.submit("/new")
	if u.c.Model != "startup-model" {
		t.Fatal(u.c.Model)
	}
}

func TestModelPickerSwitchesStartedConversation(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "openai-test")
	t.Setenv("OPENROUTER_API_KEY", "router-test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/responses":
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"saved reply"}]}]}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"gpt-6.1-sol"}]}`)
		case "/api/v1/models":
			if r.Header.Get("Authorization") != "Bearer router-test" {
				t.Error("wrong OpenRouter credentials")
			}
			fmt.Fprint(w, `{"data":[{"id":"vendor/model:free"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	http.DefaultTransport = fixtureTransport{target}
	defer func() { http.DefaultTransport = previous }()
	u := sessionApp(t, config.OpenAI)
	u.a.Config.Steering = false // Use the fixture HTTP transport instead of a WebSocket.
	if result := u.a.Submit(t.Context(), agent.Message{Text: "saved prompt"}, false); !result.OK() {
		t.Fatal(result)
	}
	if u.a.Session.Empty() {
		t.Fatal("expected started conversation")
	}
	stale, err := agent.New(u.a.Session, u.c)
	if err != nil {
		t.Fatal(err)
	}
	u.submit("/model")
	finishModelRefresh(t, u)
	if u.panel == nil || len(u.panel.Choices) != 2 || u.panel.Choices[0].Label != "openai:gpt-6.1-sol" || u.panel.Choices[1].Label != "openrouter:vendor/model:free" {
		t.Fatalf("unexpected model choices: %+v", u.panel)
	}
	u.panel.Complete(1, u.panel.Choices[1].Label)
	check := func(base, name string) {
		t.Helper()
		saved, err := u.s.Config()
		if err != nil || saved.Base != base || saved.Model != name || u.c.Model != name {
			t.Fatalf("saved %s:%s, error %v, UI %s", saved.Base, saved.Model, err, u.flash)
		}
		transcript := files.Text(u.s.File(session.TranscriptFile))
		if !strings.Contains(transcript, "saved prompt") || !strings.Contains(transcript, "saved reply") {
			t.Fatal(transcript)
		}
	}
	check(config.OpenRouter, "vendor/model:free")
	if !strings.Contains(u.signIn, "OPENROUTER_API_KEY") {
		t.Fatal(u.signIn)
	}
	if err := stale.AddContext("stale"); err == nil {
		t.Fatal("stale terminal wrote to switched conversation")
	}
	u.submit("/model another/model:free")
	check(config.OpenRouter, "another/model:free")
	other, err := agent.New(u.a.Session, u.c)
	if err != nil {
		t.Fatal(err)
	}
	oldLogin, err := u.modelEndpoint("openai")
	if err != nil {
		t.Fatal(err)
	}
	// A credential save must not overwrite remembered endpoint bindings.
	u.walletChanged(services[1].save("new-key", false))
	saved, err := u.s.Config()
	if err != nil || saved.ProviderAuth["openai"].Auth != "none" || u.c.ProviderAuth["openai"].Auth != "none" {
		t.Fatal("lost remembered auth", err)
	}
	// Another writer explicitly changes just the remembered binding.
	changed := u.c
	changed.ProviderAuth = maps.Clone(changed.ProviderAuth)
	changed.ProviderAuth["openai"] = config.EndpointAuth{Auth: "api_key", KeyEnv: "OPENAI_API_KEY"}
	if err := u.a.Update(changed); err != nil {
		t.Fatal(err)
	}
	if err := other.SelectModel(oldLogin); err == nil || !strings.Contains(err.Error(), "login changed") {
		t.Fatalf("stale login accepted: %v", err)
	}
	check(config.OpenRouter, "another/model:free")
	u.open(u.a.Session, false, false)
	u.submit("/model openai:gpt-6.1-sol")
	check(config.OpenAI, "gpt-6.1-sol")
	if u.c.Auth != "api_key" {
		t.Fatalf("login ignored: %s", u.c.Auth)
	}
	t.Setenv("OPENROUTER_API_KEY", "")
	u.submit("/model openrouter:vendor/model")
	check(config.OpenAI, "gpt-6.1-sol")
}

func TestModelSwitchRestoresSessionKeyAfterResume(t *testing.T) {
	t.Setenv("WORK_KEY", "work")
	t.Setenv("OPENAI_API_KEY", "personal")
	t.Setenv("OPENROUTER_API_KEY", "router")
	u := sessionApp(t, config.OpenAI)
	c := u.c
	c.Auth, c.KeyEnv = "api_key", "WORK_KEY"
	if err := u.a.Update(c); err != nil {
		t.Fatal(err)
	}
	u.useModel(c)
	u.submit("/model openrouter:vendor/model")
	if u.c.KeyEnv != "OPENROUTER_API_KEY" {
		t.Fatalf("wrong router binding: %s", u.c.KeyEnv)
	}
	u.open(u.a.Session, false, false)
	u.submit("/model openai:gpt-6.1-sol")
	if u.c.KeyEnv != "WORK_KEY" || u.c.Auth != "api_key" {
		t.Fatalf("lost auth override: %s %s", u.c.KeyEnv, u.c.Auth)
	}
}

func TestModelPickerAnonymousCustomChat(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected discovery request: %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[{"id":"local-only"}]}`)
	}))
	defer server.Close()
	u := sessionApp(t, server.URL)
	c := u.c
	c.Provider, c.Auth, c.KeyEnv = config.Chat, "auto", ""
	if err := u.a.Update(c); err != nil {
		t.Fatal(err)
	}
	u.useModel(c)
	u.submit("/model")
	finishModelRefresh(t, u)
	if u.panel == nil || u.panel.Choices[0].Label != "custom:local-only" {
		t.Fatalf("missing custom model: %+v", u.panel)
	}
}
