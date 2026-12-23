package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gohand/internal/agent"
	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
)

func TestAuthCommands(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	run := func(args ...string) int { return accountCommand(t.Context(), options{command: "auth", args: args}) }
	if run() != 0 || credentialStatus(options{command: "status"}) != 1 {
		t.Fatal("listing an empty store should succeed only for auth")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	fmt.Fprintln(w, "private")
	w.Close()
	if run("--key-env", "WORK_KEY") != 0 {
		t.Fatal("could not save named key")
	}
	for _, args := range [][]string{
		{"forget"}, {"forget", ""}, {"forget", "--key-env="}, {"forget", "--key-env", "WORK_KEY", "openai"},
		{"forget", "--key-env", "OTHER", "--key-env", "WORK_KEY"}, {"forget", "--default", "openai"}, {"forget", "--new-account", "chatgpt"},
		{"--key-env", "WORK_KEY", "openai"}, {"--key-env", "WORK_KEY", "--default"}, {"openai", "--port", "1234"},
	} {
		if run(args...) != 2 {
			t.Errorf("accepted %q", args)
		}
	}
	store, err := auth.Read()
	if err != nil || store.Keys["WORK_KEY"] != "private" {
		t.Fatal("ambiguous command changed key", err)
	}
	if run("forget", "--key-env", "WORK_KEY") != 0 {
		t.Fatal("named key removal failed")
	}
	store, err = auth.Read()
	if err != nil || store.Keys["WORK_KEY"] != "" {
		t.Fatal("named key not removed", err)
	}
}

func TestWalletListingShowsSourcesOnly(t *testing.T) {
	t.Setenv("WORK_KEY", "private-work")
	t.Setenv("OPENAI_API_KEY", "private-key")
	t.Setenv("OPENROUTER_API_KEY", "private-router")
	u := sessionApp(t, config.OpenAI)
	u.opts.settings["api_key_env"] = "WORK_KEY"
	if err := auth.SetKey("OPENAI_API_KEY", "private-saved"); err != nil {
		t.Fatal(err)
	}
	u.auth()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	old := os.Stdout
	os.Stdout = w
	code := accountCommand(t.Context(), options{command: "auth", settings: u.opts.settings})
	os.Stdout = old
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil || code != 0 {
		t.Fatal(code, err)
	}
	for _, text := range []string{string(out), fmt.Sprint(u.panel.Choices)} {
		for _, want := range []string{"WORK_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "environment overrides saved key"} {
			if !strings.Contains(text, want) || strings.Contains(text, "private-") {
				t.Fatal("missing wallet source or exposed secret", want)
			}
		}
	}
}

func setAutoWallet(t *testing.T, u *app, env string) {
	t.Helper()
	c := u.c
	c.Auth, c.KeyEnv = "auto", env
	if err := c.SetModel(c.Model); err != nil {
		t.Fatal(err)
	}
	if err := u.a.Update(c); err != nil {
		t.Fatal(err)
	}
	u.useModel(c)
}

func TestRemoveAutoPlanCannotBillKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "private")
	u := sessionApp(t, config.OpenAI)
	seedWalletPlan(t, true)
	setAutoWallet(t, u, "OPENAI_API_KEY")
	stale, err := agent.New(u.s, u.c)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) }))
	defer srv.Close()
	t.Setenv("GOHAND_AUTH_BASE", srv.URL)
	before := files.Text(config.Path("config.json"))
	u.removeWallet(services[0])
	finishImageTurn(t, u)
	saved, err := u.s.Config()
	if err != nil || saved.Auth != "chatgpt" || u.c.Auth != "chatgpt" || saved.OptionScope != "codex" || auth.Problem(u.c) == nil || files.Text(config.Path("config.json")) != before {
		t.Fatal("removing plan changed selection", err)
	}
	if err := stale.Update(stale.Config); err == nil {
		t.Fatal("stale writer reset wallet pin")
	}
	u.submit("/model openai:" + u.c.Model)
	if u.c.Auth != "api_key" {
		t.Fatal("key unavailable after explicit selection")
	}
}

func TestAutoWalletBeforeLogin(t *testing.T) {
	for _, key := range []string{"", "private"} {
		t.Run(fmt.Sprintf("hasKey=%t", key != ""), func(t *testing.T) {
			t.Setenv("OPENAI_API_KEY", key)
			u := sessionApp(t, config.OpenAI)
			setAutoWallet(t, u, "OPENAI_API_KEY")
			before := files.Text(u.s.File("config.json"))
			finish := u.walletChange()
			finish("", context.Canceled)
			if u.c.Auth != "auto" || u.a.Config.Auth != "auto" || files.Text(u.s.File("config.json")) != before {
				t.Fatal("cancelled login changed the active wallet")
			}
			finish = u.walletChange()
			seedWalletPlan(t, true)
			finish("Signed in", nil)
			if key != "" {
				if u.c.Auth != "api_key" || u.c.CheckScope() != nil {
					t.Fatal("lost automatic key wallet")
				}
				return
			}
			if u.c.Auth != "auto" || u.panel == nil || u.panel.Choices[u.panel.Index].Hint != "/model" {
				t.Fatal("expected first-run model choice")
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) }))
			defer srv.Close()
			t.Setenv("GOHAND_AUTH_BASE", srv.URL)
			u.removeWallet(services[0])
			finishImageTurn(t, u)
			store, err := auth.Read()
			if err != nil || store.HasPlan() || u.c.Auth != "auto" {
				t.Fatal("could not remove first-run credential", err)
			}
		})
	}
}

func TestRemoveNamedAutoKeyDoesNotSwitchToPlan(t *testing.T) {
	t.Setenv("WORK_KEY", "")
	u := sessionApp(t, config.OpenAI)
	seedWalletPlan(t, true)
	if err := auth.SetKey("WORK_KEY", "private"); err != nil {
		t.Fatal(err)
	}
	setAutoWallet(t, u, "WORK_KEY")
	u.removeWallet(service{label: "WORK_KEY", env: "WORK_KEY"})
	finishImageTurn(t, u)
	saved, err := u.s.Config()
	if err != nil || saved.Auth != "api_key" || saved.KeyEnv != "WORK_KEY" || auth.Problem(u.c) == nil {
		t.Fatal("lost named key pin", err)
	}
}

func TestChatGPTDefaultKeepsNamedKey(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	if err := config.Save(Item{"provider": config.Responses, "api_key_env": "WORK_KEY"}); err != nil {
		t.Fatal(err)
	}
	if err := services[0].defaults(); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Load()
	if err != nil || settings.String("auth") != "chatgpt" || settings.String("api_key_env") != "WORK_KEY" {
		t.Fatal("plan default lost named key or plan pin", err)
	}
}

func TestChatGPTDefaultWithEndpointOverride(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("WORK_KEY", "work")
	t.Setenv("OPENAI_API_KEY", "personal")
	seedWalletPlan(t, true)
	if err := services[0].defaults(); err != nil {
		t.Fatal(err)
	}
	settings, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	const base = "https://example.test/v1"
	c, err := config.New(t.TempDir(), false, settings, Item{"api_base": base, "api_key_env": "WORK_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if key, kind, ok := auth.CachedToken(c); !ok || key != "work" || kind != "api_key" {
		t.Fatal("custom endpoint did not use the explicitly requested key")
	}
	c, err = config.New(t.TempDir(), false, settings, Item{"api_base": base})
	if err != nil || c.APIKeyEnv() != "" || c.UsesChatGPT(true, true) {
		t.Fatal("custom endpoint inherited an OpenAI credential", err)
	}
	c, err = config.New(t.TempDir(), false, settings, Item{"api_base": config.OpenAI + "/"})
	if err != nil || c.Auth != "chatgpt" {
		t.Fatal("same endpoint lost the ChatGPT default", err)
	}
}
