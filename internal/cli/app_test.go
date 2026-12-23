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

func TestFirstWalletDoesNotSelectProvider(t *testing.T) {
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
	u.addWallet(2)
	u.panel.Complete(0, "unit-test-key")
	if u.panel == nil || u.panel.Choices[u.panel.Index].Hint != "/model" {
		t.Fatal("no route to model selection", u.panel)
	}
	if u.c.Provider != config.Responses || u.a.Config.Provider != config.Responses {
		t.Fatal("changed an active conversation")
	}
	settings, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := config.New(o.dir, true, settings, nil)
	if err != nil || fresh.Base != config.OpenAI {
		t.Fatal(fresh, err)
	}
	t.Setenv("OPENAI_API_KEY", "from-env")
	u.auth()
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

func TestRouterLoginKeepsOnlySameEndpointPreferences(t *testing.T) {
	for _, base := range []string{"", config.OpenRouter + "/", "https://other.example/api"} {
		t.Run(base, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			settings := Item{"provider": "openrouter", "api_base": base, "auth": "none", "api_key_env": "OLD_KEY", "model": "vendor/chosen", "context_window": 50000, "model_options": Item{"vendor/chosen": Item{"max_output_tokens": 4000}}, "request_extra": Item{"temperature": 0.3}, "theme": "light"}
			if err := config.Save(settings); err != nil {
				t.Fatal(err)
			}
			if _, err := services[2].save("fixture-key", true); err != nil {
				t.Fatal(err)
			}
			got, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			if got["api_base"] != config.OpenRouter || got["api_key_env"] != "OPENROUTER_API_KEY" || got["auth"] != nil || got["theme"] != "light" {
				t.Fatal(got)
			}
			if base == "https://other.example/api" {
				if got["model"] != config.RouterModel || got["model_options"] != nil || got["context_window"] != nil || got["request_extra"] != nil {
					t.Fatal("kept settings for a different endpoint", got)
				}
			} else if got["model"] != "vendor/chosen" || got.Int("context_window") != 50000 || got.Get("model_options").Get("vendor/chosen").Int("max_output_tokens") != 4000 || got.Get("request_extra").Number("temperature") != 0.3 {
				t.Fatal("lost settings", got)
			}
		})
	}
}

func TestRemovedLicenseCommandIsNotAPrompt(t *testing.T) {
	for _, args := range [][]string{{"license"}, {"license", "--third-party"}, {"--model", "test", "license"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted removed command %q", args)
		}
	}
	if o, err := parse([]string{"--", "license"}); err != nil || o.first != "license" {
		t.Errorf("explicit first message: %q, %v", o.first, err)
	}
	if o, err := parse([]string{"-p", "license"}); err != nil || o.task != "license" {
		t.Errorf("explicit print task: %q, %v", o.task, err)
	}
}
