// Package auth owns credentials. No token is stored in a session or request trace.
package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
)

const planScope = "chatgpt.tokens.use.direct"
const UsageURL = "https://chatgpt.com/settings/usage"

type Account struct {
	Subject   string   `json:"subject"`
	Email     string   `json:"email"`
	Issuer    string   `json:"issuer"`
	ClientID  string   `json:"client_id"`
	HostID    string   `json:"ext_agent_host_id"`
	Access    string   `json:"access_token,omitempty"`
	Refresh   string   `json:"refresh_token,omitempty"`
	IDToken   string   `json:"id_token,omitempty"`
	Expires   float64  `json:"expires_at,omitempty"`
	TokenType string   `json:"token_type,omitempty"`
	Scopes    []string `json:"scopes"`
	Plan      bool     `json:"plan_usage"`
	Saved     string   `json:"saved_at"`
}
type Store struct {
	Active   string              `json:"active"`
	Accounts map[string]*Account `json:"accounts"`
	Keys     map[string]string   `json:"api_keys,omitempty"`
}

func Read() (Store, error) {
	var s Store
	err := files.ReadJSON(config.Path("auth.json"), &s)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if s.Accounts == nil {
		s.Accounts = make(map[string]*Account)
	}
	if s.Keys == nil {
		s.Keys = make(map[string]string)
	}
	return s, err
}

func (s Store) Account() *Account { return s.Accounts[s.Active] }
func (s Store) HasPlan() bool     { a := s.Account(); return a != nil && a.Plan && a.Refresh != "" }
func (s Store) Key(name string) string {
	if name == "" {
		return ""
	}
	if k := os.Getenv(name); k != "" {
		return k
	}
	return s.Keys[name]
}

func (s Store) Kind(c config.Config) string {
	if c.Auth == "none" {
		return "none"
	}
	env := c.APIKeyEnv()
	key := s.Key(env)
	if c.UsesChatGPT(s.HasPlan(), key != "") {
		return "chatgpt"
	}
	if key != "" && c.Auth != "chatgpt" {
		return "api_key"
	}
	return "none"
}

// An automatic sign-in can change in another process after the session
// resolved its model options. Never send those options under different billing.
func scopeChanged(c config.Config, kind string) bool {
	return c.OptionScope == "codex" && kind == "api_key" || c.OptionScope == "openai" && kind == "chatgpt"
}

// KeyCommand names the command that writes the key used by this configuration.
func KeyCommand(env string) string {
	switch env {
	case "OPENAI_API_KEY":
		return "gohand auth openai"
	case "OPENROUTER_API_KEY":
		return "gohand auth openrouter"
	default:
		return "gohand auth --key-env " + env
	}
}

func Problem(c config.Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	if c.Auth == "none" {
		return nil
	}
	s, err := Read()
	if err != nil {
		return err
	}
	kind := s.Kind(c)
	if kind == "chatgpt" && !s.HasPlan() {
		return errors.New("Not signed in with ChatGPT. Run `gohand auth chatgpt`.")
	}
	if kind != "none" {
		return nil
	}
	env := c.APIKeyEnv()
	base := strings.TrimRight(c.Base, "/")
	if env == "" && (base == config.OpenAI || base == config.OpenRouter) {
		return errors.New("No API key variable configured. Use --api-key-env VAR and save the key with `gohand auth --key-env VAR`.")
	}
	switch base {
	case config.OpenAI:
		if c.Auth == "api_key" {
			return fmt.Errorf("No OpenAI API key. Save one with `%s`, or set %s.", KeyCommand(env), env)
		}
		return fmt.Errorf("Not signed in. Add credentials with:\n  gohand auth chatgpt     sign in with ChatGPT (uses your Plus or Pro plan)\n  %-23s save an OpenAI API key (or set %s)\n  gohand auth openrouter  save an OpenRouter API key", KeyCommand(env), env)
	case config.OpenRouter:
		return fmt.Errorf("No OpenRouter API key. Save one with `%s`, or set %s.", KeyCommand(env), env)
	}
	return nil
}

// Only callers without cancellation can wait in a blocking file lock.
func lockAuth(ctx context.Context) (*os.File, error) {
	path := config.Path("auth.lock")
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := files.Lock(path, ctx.Done() == nil)
		if !errors.Is(err, files.ErrBusy) {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func update(ctx context.Context, edit func(*Store) error) error {
	lock, err := lockAuth(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := Read()
	if err != nil {
		return err
	}
	if err = edit(&s); err != nil {
		return err
	}
	return files.WriteJSON(config.Path("auth.json"), s)
}

func SetKey(name, value string) error {
	return update(context.Background(), func(s *Store) error {
		if value == "" {
			delete(s.Keys, name)
		} else {
			s.Keys[name] = value
		}
		return nil
	})
}

func (a *Account) matchesIssuer() bool { return a.Issuer != "" && a.Issuer == base() }

func (a *Account) clear()      { a.Access = ""; a.Refresh = ""; a.IDToken = ""; a.Expires = 0 }
func (a *Account) fresh() bool { return a.Access != "" && a.Expires > float64(time.Now().Unix()+300) }
func (a *Account) apply(token tokenResponse) error {
	if token.Access == "" || token.Refresh == "" || token.Expires <= 0 {
		return errors.New("token response is missing access_token, refresh_token or expires_in")
	}
	a.Access = token.Access
	a.Refresh = token.Refresh
	a.Expires = float64(time.Now().Unix()) + token.Expires
	a.TokenType = "Bearer"
	if token.Type != "" {
		a.TokenType = token.Type
	}
	if token.IDToken != "" {
		a.IDToken = token.IDToken
	}
	if token.Scope != "" {
		a.Scopes = strings.Fields(token.Scope)
	}
	a.Plan = slices.Contains(a.Scopes, planScope)
	a.Saved = time.Now().UTC().Format(time.RFC3339)
	return nil
}

// CachedToken is for speculative connections only. Never refresh a token,
// take the credential writer lock, or prompt for sign-in before submission.
func CachedToken(c config.Config) (token, kind string, ok bool) {
	s, err := Read()
	if err != nil {
		return "", "", false
	}
	kind = s.Kind(c)
	if scopeChanged(c, kind) {
		return "", "", false
	}
	switch kind {
	case "chatgpt":
		if s.HasPlan() && s.Account().fresh() {
			return s.Account().Access, kind, true
		}
	case "api_key":
		key := s.Key(c.APIKeyEnv())
		return key, kind, key != ""
	case "none":
		return "", kind, c.Auth == "none"
	}
	return "", kind, false
}

// CatalogKey scopes a model list to the endpoint and billing identity without
// putting the URL or credential in a filename.
func (s Store) CatalogKey(c config.Config) string {
	return s.catalogKey(c, s.Kind(c), s.Key(c.APIKeyEnv()))
}

func (s Store) catalogKey(c config.Config, kind, key string) string {
	switch kind {
	case "chatgpt":
		key = s.Active
	case "none":
		key = ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.Base+"\x00"+string(c.Provider)+"\x00"+kind+"\x00"+key)))
}

// Token accepts the token rejected by a previous 401. A different token on
// disk means another process has already rotated it under the same lock.
func Token(ctx context.Context, c config.Config, rejected string) (token, kind string, err error) {
	return TokenForCatalog(ctx, c, rejected, "")
}

// TokenForCatalog pins discovery to the same identity across retries and
// credential rotation under the writer lock. An empty key disables pinning.
func TokenForCatalog(ctx context.Context, c config.Config, rejected, expected string) (token, kind string, err error) {
	if err = c.Check(); err != nil {
		return
	}
	s, err := Read()
	if err != nil {
		return
	}
	kind = s.Kind(c)
	key := s.Key(c.APIKeyEnv())
	if expected != "" && expected != s.catalogKey(c, kind, key) {
		return "", kind, errors.New("model catalog identity changed")
	}
	if scopeChanged(c, kind) {
		return "", "", errors.New("OpenAI sign-in changed; reopen the session to reload model settings before sending")
	}
	switch kind {
	case "api_key":
		return key, kind, nil
	case "none":
		return "", kind, nil
	}
	a := s.Account()
	if a != nil && a.fresh() && a.Access != rejected {
		return a.Access, kind, nil
	}
	var invalid error
	err = update(ctx, func(s *Store) error {
		if expected != "" && expected != s.CatalogKey(c) {
			return errors.New("model catalog identity changed")
		}
		a := s.Account()
		if a == nil || a.Refresh == "" {
			return errors.New("not signed in with ChatGPT; run `gohand auth chatgpt`")
		}
		if a.fresh() && a.Access != rejected {
			token = a.Access
			return nil
		}
		if !a.matchesIssuer() {
			return errors.New("saved ChatGPT issuer does not match; check GOHAND_AUTH_BASE or run `gohand auth chatgpt --new-account`")
		}
		t, err := exchange(ctx, a.Issuer, url.Values{"grant_type": {"refresh_token"}, "client_id": {a.ClientID}, "refresh_token": {a.Refresh}, "resource": {config.OpenAI}})
		if err != nil {
			var oauth *oauthError
			if errors.As(err, &oauth) && slices.Contains([]string{"invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused"}, oauth.Code) {
				a.clear()
				invalid = fmt.Errorf("the ChatGPT sign-in is no longer valid (%s); run `gohand auth chatgpt`", oauth.Code)
				return nil
			}
			return fmt.Errorf("token refresh failed (%w)", err)
		}
		if err = a.apply(t); err != nil {
			return err
		}
		if !a.Plan {
			return errors.New("ChatGPT plan usage was not granted; run `gohand auth chatgpt`")
		}
		token = a.Access
		return nil
	})
	if err == nil {
		err = invalid
	}
	return
}
