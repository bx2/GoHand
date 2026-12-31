package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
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
				scope := planScope
				if q.Get("client_id") == "test-client" {
					scope = "openid" // Reauthentication without plan permission.
				}
				send(obj.Object{"access_token": "first", "refresh_token": "initial", "id_token": token, "scope": scope, "expires_in": 3600})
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
	open := func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || !strings.HasPrefix(raw, server.URL+"/api/accounts/authorize?") {
			t.Fatal("wrong login endpoint")
		}
		q := u.Query()
		authorize <- q
		if (q.Get("client_id") != dynamicClient && q.Get("client_id") != "test-client") || !strings.Contains(q.Get("scope"), planScope) || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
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
	}
	account, err := Login(ctx, 0, false, open)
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
	t.Setenv("GOHAND_AUTH_BASE", server.URL+"/")
	if token, kind, err := Token(ctx, cfg, "first"); err != nil || kind != "chatgpt" || token != "second" {
		t.Fatal("refresh", err)
	}
	// A denied replacement must leave the working plan and its rotated
	// credential intact, even when a billable API key is also available.
	t.Setenv("OPENAI_API_KEY", "personal")
	if _, err := Login(ctx, 0, false, open); err == nil || !strings.Contains(err.Error(), "plan usage was not granted") {
		t.Fatalf("expected plan denial on reauthentication, got %v", err)
	}
	store, err := Read()
	if err != nil || !store.HasPlan() || store.Account().Refresh != "rotated" || store.Kind(cfg) != "chatgpt" {
		t.Fatal("denied replacement changed the active wallet", err)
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

func TestLoginExchangeError(t *testing.T) {
	for _, tc := range []struct {
		code string
		want []string
	}{
		{"invalid_grant", []string{"invalid_grant", "fresh code", "Go, Plus, Pro, or Business", "allow plan usage for GoHand", "API key", "gohand auth openai", "gohand auth chatgpt"}},
		{"invalid_client", []string{"code exchange failed", "invalid_client", "gohand auth chatgpt"}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			t.Setenv("OPENAI_API_KEY", "")
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/accounts/oauth/token" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(obj.Object{"error": tc.code})
			}))
			defer server.Close()
			t.Setenv("GOHAND_AUTH_BASE", server.URL)
			_, err := Login(ctx, 0, false, func(raw string) {
				u, parseErr := url.Parse(raw)
				if parseErr != nil {
					t.Fatal(parseErr)
				}
				q := u.Query()
				values := url.Values{"code": {"local-code"}, "client_id": {"oaiapp_test"}, "state": {q.Get("state")}}
				req, reqErr := http.NewRequestWithContext(ctx, "GET", q.Get("redirect_uri")+"?"+values.Encode(), nil)
				if reqErr != nil {
					t.Fatal(reqErr)
				}
				resp, doErr := client.Do(req)
				if doErr != nil {
					t.Fatal(doErr)
				}
				resp.Body.Close()
			})
			if err == nil {
				t.Fatal("expected sign-in to fail")
			}
			msg := err.Error()
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing %q", msg, want)
				}
			}
			if tc.code == "invalid_grant" && strings.Contains(msg, "code exchange failed") {
				t.Fatalf("invalid_grant still used the generic exchange error: %q", msg)
			}
			if _, statErr := os.Stat(config.Path("auth.json")); !os.IsNotExist(statErr) {
				t.Fatal("failed sign-in saved credentials", statErr)
			}
		})
	}
}

type unexpectedIssuer struct{ t *testing.T }

func (u unexpectedIssuer) RoundTrip(r *http.Request) (*http.Response, error) {
	u.t.Errorf("unexpected %s to %s", r.Method, r.URL)
	r.Body.Close()
	if r.Method == "GET" {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"revocation_endpoint":"https://other.invalid/revoke"}`))}, nil
	}
	return &http.Response{StatusCode: 400, Body: http.NoBody}, nil
}

func TestRefreshAndLogoutRequireMatchingIssuer(t *testing.T) {
	t.Setenv("GOHAND_AUTH_BASE", "https://other.invalid")
	for _, issuer := range []string{"https://original.invalid", ""} {
		t.Run("issuer="+issuer, func(t *testing.T) {
			t.Setenv("GOHAND_HOME", t.TempDir())
			old := client
			client = &http.Client{Transport: unexpectedIssuer{t}}
			defer func() { client = old }()
			a := &Account{Issuer: issuer, Plan: true, Refresh: "refresh", Access: "expired"}
			s := Store{Active: "me", Accounts: map[string]*Account{"me": a}}
			if err := files.WriteJSON(config.Path("auth.json"), s); err != nil {
				t.Fatal(err)
			}
			c, err := config.New(t.TempDir(), true, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if token, _, err := Token(t.Context(), c, ""); token != "" || err == nil || !strings.Contains(err.Error(), "issuer") {
				t.Errorf("expected an issuer error, got %v", err)
			}
			if s, err := Read(); err != nil || !s.HasPlan() || s.Account().Refresh != a.Refresh {
				t.Fatal("refresh changed the saved sign-in", err)
			}
			if revoked, err := Logout(t.Context()); err != nil || revoked {
				t.Fatal("expected local sign-out only", err)
			}
			if s, err := Read(); err != nil || s.Account() != nil && (s.Account().Refresh != "" || s.Account().Access != "") {
				t.Fatal("sign-out left local credentials", err)
			}
		})
	}
}
