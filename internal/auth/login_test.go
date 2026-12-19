package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestLoginRefreshLogout(t *testing.T) {
	t.Setenv("GOHAND_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	authorize := make(chan url.Values, 1)
	revoked := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := json.NewEncoder(w).Encode
		issuer := "http://" + r.Host
		switch r.URL.Path {
		case "/api/accounts/oauth/token":
			if r.FormValue("client_id") != "test-client" || r.FormValue("resource") != config.OpenAI {
				t.Error("wrong registration or resource")
			}
			switch r.FormValue("grant_type") {
			case "authorization_code":
				q := <-authorize
				challenge := sha256.Sum256([]byte(r.FormValue("code_verifier")))
				if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) || q.Get("redirect_uri") != r.FormValue("redirect_uri") || r.FormValue("code") != "local-code" {
					t.Error("incorrect code exchange")
				}
				claims := obj.Object{"iss": issuer, "aud": "test-client", "exp": time.Now().Unix() + 3600, "nonce": q.Get("nonce"), "sub": "local-user"}
				token := "fixture." + base64.RawURLEncoding.EncodeToString([]byte(obj.Compact(claims))) + ".fixture"
				send(obj.Object{"access_token": "first", "refresh_token": "initial", "id_token": token, "scope": planScope, "expires_in": 3600})
			case "refresh_token":
				if r.FormValue("refresh_token") != "initial" {
					t.Error("wrong refresh token")
				}
				send(obj.Object{"access_token": "second", "refresh_token": "rotated", "expires_in": 3600})
			default:
				http.Error(w, "bad grant", 400)
			}
		case "/.well-known/openid-configuration":
			send(obj.Object{"revocation_endpoint": issuer + "/revoke"})
		case "/revoke":
			revoked <- r.FormValue("token")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GOHAND_AUTH_BASE", server.URL)
	account, err := Login(ctx, 0, false, func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || !strings.HasPrefix(raw, server.URL+"/api/accounts/authorize?") {
			t.Fatal("wrong login endpoint")
		}
		q := u.Query()
		authorize <- q
		if q.Get("client_id") != dynamicClient || !strings.Contains(q.Get("scope"), planScope) || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
			t.Fatal("bad local callback or scope")
		}
		for _, state := range []string{"wrong", q.Get("state")} {
			values := url.Values{"code": {"local-code"}, "client_id": {"test-client"}, "state": {state}}
			req, err := http.NewRequestWithContext(ctx, "GET", q.Get("redirect_uri")+"?"+values.Encode(), nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if (state == "wrong" && resp.StatusCode != 400) || (state != "wrong" && resp.StatusCode != 200) {
				t.Fatalf("unexpected callback status %d", resp.StatusCode)
			}
		}
	})
	if err != nil || !account.Plan || account.Subject != "local-user" {
		t.Fatal("login", err)
	}
	if info, err := os.Stat(config.Path("auth.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("credential permissions", err)
	}
	cfg, err := config.New(t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token, kind, err := Token(ctx, cfg, "first"); err != nil || kind != "chatgpt" || token != "second" {
		t.Fatal("refresh", err)
	}
	if ok, err := Logout(ctx); err != nil || !ok {
		t.Fatal("logout", err)
	}
	if len(revoked) != 1 || <-revoked != "rotated" {
		t.Fatal("did not revoke the rotated token")
	}
	if store, err := Read(); err != nil || store.HasPlan() || store.Account() != nil && store.Account().Refresh != "" {
		t.Fatal("refresh credential survived logout", err)
	}
}
