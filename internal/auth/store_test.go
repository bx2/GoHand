package auth

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

func TestCredentialScope(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "router-key")
	t.Setenv("PROXY_KEY", "proxy-key")
	if err := SetKey("OPENAI_API_KEY", "stored-key"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(config.Path("auth.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	type settings = obj.Object
	const proxy = "https://api.openai.com.invalid/v1"
	for _, tc := range []struct {
		name            string
		personal, flags settings
		key             string
	}{
		{"default", nil, nil, "stored-key"},
		{"openrouter", nil, settings{"provider": "openrouter"}, "router-key"},
		{"custom", settings{"api_base": proxy}, nil, ""},
		{"override model service", settings{"api_key_env": "OPENAI_API_KEY"}, settings{"api_base": proxy}, ""},
		{"override router", settings{"provider": config.Chat, "api_key_env": "OPENROUTER_API_KEY"}, settings{"api_base": proxy}, ""},
		{"explicit", nil, settings{"api_base": proxy, "api_key_env": "PROXY_KEY"}, "proxy-key"},
		{"deliberate proxy", settings{"api_base": proxy, "api_key_env": "OPENAI_API_KEY"}, nil, "stored-key"},
		{"none", settings{"auth": "none"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := config.New(t.TempDir(), false, tc.personal, tc.flags)
			if err != nil {
				t.Fatal(err)
			}
			key, kind, err := Token(t.Context(), c, "")
			if err != nil || key != tc.key || (kind == "none") != (tc.key == "") {
				t.Fatalf("unexpected credential kind %q for %s: %v", kind, c.Base, err)
			}
		})
	}
}

func TestCachedTokenNeverRefreshes(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := CachedToken(c); ok {
		t.Fatal("no credentials")
	}
	a := &Account{Plan: true, Access: "cached", Refresh: "refresh"}
	s := Store{Active: "me", Accounts: map[string]*Account{"me": a}}
	for _, fresh := range []bool{false, true} {
		if fresh {
			a.Expires = float64(time.Now().Add(time.Hour).Unix())
		}
		if err := files.WriteJSON(config.Path("auth.json"), s); err != nil {
			t.Fatal(err)
		}
		if err := c.SetModel(c.Model); err != nil {
			t.Fatal(err)
		}
		before := files.Text(config.Path("auth.json"))
		token, kind, ok := CachedToken(c)
		if ok != fresh || fresh && (kind != "chatgpt" || token != "cached") || !fresh && token != "" {
			t.Fatal("unexpected cached credential")
		}
		if files.Exists(config.Path("auth.lock")) || before != files.Text(config.Path("auth.json")) {
			t.Fatal("modified the credential store")
		}
	}
}

func TestAutoScopeChangeRequiresReload(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "key")
	load := func() config.Config {
		c, err := config.New(t.TempDir(), false, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	api := load()
	if err := files.WriteJSON(config.Path("auth.json"), obj.Object{"active": "test", "accounts": obj.Object{"test": obj.Object{"refresh_token": "test", "plan_usage": true, "access_token": "plan", "expires_at": time.Now().Unix() + 3600}}}); err != nil {
		t.Fatal(err)
	}
	check := func(c config.Config) {
		t.Helper()
		if _, _, ok := CachedToken(c); ok {
			t.Fatal("preconnected with stale options")
		}
		if tok, _, err := Token(t.Context(), c, ""); err == nil || tok != "" {
			t.Fatal("sent with stale options")
		}
	}
	check(api)
	plan := load()
	if err := os.Remove(config.Path("auth.json")); err != nil {
		t.Fatal(err)
	}
	check(plan)
	if tok, _, err := Token(t.Context(), load(), ""); tok != "key" || err != nil {
		t.Fatal(err)
	}
}

func TestTokenDeadlineWhileWaitingForAuthLock(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	c, err := config.New(t.TempDir(), true, nil, obj.Object{"auth": "chatgpt"})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := files.Lock(config.Path("auth.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	// Release a stuck waiter so a regression doesn't hang the package.
	release := time.AfterFunc(3*time.Second, func() { lock.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	_, _, err = Token(ctx, c, "")
	if !release.Stop() {
		t.Fatal("Token waited for the credential lock after its deadline")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

func TestCanceledLoginDoesNotStartSignIn(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Login(ctx, 0, false, func(string) { t.Error("opened a sign-in page") })
	if !errors.Is(err, context.Canceled) || files.Exists(config.Path("host_id")) {
		t.Fatal("canceled login should not register a host", err)
	}
}

func TestCatalogRejectsChangedKey(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "first")
	c, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := Store{}.CatalogKey(c)
	if token, _, err := TokenForCatalog(t.Context(), c, "", key); err != nil || token != "first" {
		t.Fatal("matching identity rejected", err)
	}
	t.Setenv("OPENAI_API_KEY", "second")
	if token, _, err := TokenForCatalog(t.Context(), c, "", key); err == nil || token != "" {
		t.Fatal("changed identity accepted")
	}
}
