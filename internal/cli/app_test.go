package cli

import (
	"os"
	"strings"
	"testing"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/termui"
)

func TestProviderChangeIsForNewSessions(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	o := options{dir: t.TempDir(), flags: Item{}}
	c, err := config.New(o.dir, true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := &app{opts: o, c: c, ctx: t.Context()}
	u.a, err = o.start(u.s, c)
	if err != nil {
		t.Fatal(err)
	}
	u.s = u.a.Session
	u.s.State.Turn = 1
	router := services[2]
	msg, err := router.save("unit-test-key", true)
	if err != nil {
		t.Fatal(err)
	}
	u.connected(router, msg, nil)
	if u.c.Provider != config.Responses || u.a.Config.Provider != config.Responses {
		t.Fatal("changed an active conversation")
	}
	fresh, err := config.New(o.dir, true, u.opts.settings, nil)
	if err != nil || fresh.Base != config.OpenRouter {
		t.Fatal(fresh, err)
	}
	u.logout()
	if u.panel == nil || u.panel.Choices[u.panel.Index].Label != "Keep everything" {
		t.Fatal(u.panel)
	}
	u.key(termui.Enter)
	store, err := auth.Read()
	if err != nil || store.Keys[router.env] == "" {
		t.Fatal("Enter deleted a key", err)
	}
	for _, file := range []string{"config.json", "session.jsonl", "transcript.json"} {
		if strings.Contains(files.Text(u.s.File(file)), "unit-test-key") {
			t.Fatal("key in", file)
		}
	}
}

func TestCleanupSkipsSessionLinks(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	outside := t.TempDir()
	inside := config.Path("sessions", "victim")
	if err := os.MkdirAll(config.Path("sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, inside); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside+"/log/outputs", 0700); err != nil {
		t.Fatal(err)
	}
	path := outside + "/log/outputs/1.txt"
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if cleanup(options{args: []string{"--days", "0"}}) != 0 || files.Text(path) != "keep" {
		t.Fatal("cleanup escaped home")
	}
}

func TestTerminalSafety(t *testing.T) {
	for _, text := range []string{"\x1b]52;c;secret\a\x1b[2J", "\u009b31mabc\rchange", "\n\t🦊\x00"} {
		if strings.ContainsAny(safe(text), "\x00\x1b\x07\u009b\r") {
			t.Fatal("unsafe text")
		}
	}
	if got := proxyDisplay("https://user:p?@ss@proxy.test"); got != "https://***@proxy.test" {
		t.Fatal(got)
	}
}

func TestOpenAIDefaultResetsCredentialSource(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OLD_SERVICE_KEY", "")
	if err := files.WriteJSON(config.Path("config.json"), Item{"provider": config.Responses, "api_key_env": "OLD_SERVICE_KEY", "model": "chosen-model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := services[1].save("fixture-key", true); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.New(t.TempDir(), true, settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.APIKeyEnv() != "OPENAI_API_KEY" || auth.Problem(c) != nil || c.Model != "chosen-model" || c.Auth != "api_key" {
		t.Fatalf("model=%q auth=%q key source=%q problem=%v", c.Model, c.Auth, c.APIKeyEnv(), auth.Problem(c))
	}
}
