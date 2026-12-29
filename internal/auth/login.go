package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

const dynamicClient = "dynamic_agent_client"
const callback = "/auth/callback"

func base() string {
	if s := os.Getenv("GOHAND_AUTH_BASE"); s != "" {
		return strings.TrimRight(s, "/")
	}
	return "https://auth.openai.com"
}

var client = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type tokenResponse struct {
	Access  string  `json:"access_token"`
	Refresh string  `json:"refresh_token"`
	IDToken string  `json:"id_token"`
	Expires float64 `json:"expires_in"`
	Scope   string  `json:"scope"`
	Type    string  `json:"token_type"`
}
type oauthError struct {
	Status int
	Code   string
}

func (e *oauthError) Error() string { return fmt.Sprintf("HTTP %d, %s", e.Status, e.Code) }

var validCode = regexp.MustCompile(`^[a-z_]{1,60}$`)

func request(ctx context.Context, endpoint string, data url.Values, dst any) error {
	method := "GET"
	if data != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gohand/"+config.Version)
	if data != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode/100 != 2 {
		var body obj.Object
		_ = dec.Decode(&body)
		code := body.String("error")
		if code == "" {
			code = body.Get("error").String("code")
		}
		if !validCode.MatchString(code) {
			code = "no error code"
		}
		return &oauthError{resp.StatusCode, code}
	}
	if dst == nil {
		return nil
	}
	return dec.Decode(dst)
}

func exchange(ctx context.Context, data url.Values) (tokenResponse, error) {
	var t tokenResponse
	err := request(ctx, base()+"/api/accounts/oauth/token", data, &t)
	return t, err
}

// OpenAI can finish the browser sign-in and still reject the code exchange with
// a bare invalid_grant. That commonly means the selected account cannot use
// ChatGPT plan usage. The same code also covers a used or expired sign-in code.
func exchangeError(err error) error {
	var oauth *oauthError
	if errors.As(err, &oauth) && oauth.Code == "invalid_grant" {
		return fmt.Errorf("Browser sign-in completed, but OpenAI rejected the token exchange (%w). ChatGPT plan usage needs a Go, Plus, Pro, or Business plan, and a Business workspace must allow plan usage for the app. Retry with an eligible account, or use `gohand auth openai`. If the plan is eligible, run `gohand auth chatgpt` again in case the sign-in code was used or expired", err)
	}
	return fmt.Errorf("code exchange failed (%w); run `gohand auth chatgpt` again", err)
}

func randomString() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func hostID() (string, error) {
	path := config.Path("host_id")
	lock, err := files.Lock(config.Path("auth.lock"), true)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if id := strings.TrimSpace(files.Text(path)); strings.HasPrefix(id, "urn:uuid:") {
		return id, nil
	}
	id := "urn:uuid:" + files.UUID(files.UUIDHex())
	return id, files.Write(path, []byte(id+"\n"))
}

// Only accept tokens received directly from the token endpoint, never a token
// supplied by the browser. The callback carries a single-use code and state.
func claims(id, issued, nonce string) (obj.Object, error) {
	parts := strings.Split(id, ".")
	if len(parts) < 2 {
		return nil, errors.New("malformed ID token")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	var c obj.Object
	if err != nil || json.Unmarshal(b, &c) != nil {
		return nil, errors.New("malformed ID token")
	}
	aud, _ := c["aud"].([]any)
	switch {
	case c.String("iss") != base():
		return nil, errors.New("ID token issuer does not match")
	case c.String("aud") != issued && !slices.Contains(aud, any(issued)):
		return nil, errors.New("ID token audience does not match the issued client ID")
	case c.Int("exp") < int(time.Now().Unix())-60:
		return nil, errors.New("ID token has expired")
	case c.String("nonce") != nonce:
		return nil, errors.New("ID token nonce does not match this sign-in")
	case c.String("sub") == "":
		return nil, errors.New("ID token has no subject")
	}
	return c, nil
}

func Login(ctx context.Context, port int, newAccount bool, open func(string)) (*Account, error) {
	s, err := Read()
	if err != nil {
		return nil, err
	}
	host, err := hostID()
	if err != nil {
		return nil, err
	}
	prev := s.Account()
	reauth := !newAccount && prev != nil && prev.ClientID != ""
	id := dynamicClient
	if reauth {
		id = prev.ClientID
	}
	verifier, state, nonce := randomString(), randomString(), randomString()
	challenge := sha256.Sum256([]byte(verifier))
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil && port != 0 {
		listener, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	if err != nil {
		return nil, err
	}
	redirect := "http://" + listener.Addr().String() + callback
	reply := make(chan url.Values, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callback || r.Method != "GET" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "This sign-in link does not match the pending GoHand sign-in.", 400)
			return
		}
		if q.Get("error") != "" || q.Get("code") == "" {
			http.Error(w, "ChatGPT was not connected. You can close this window.", 400)
		} else {
			fmt.Fprintln(w, "Signed in. You can close this window and return to the terminal.")
		}
		select {
		case reply <- q:
		default:
		}
	})}
	go srv.Serve(listener)
	defer srv.Close()
	params := url.Values{"client_id": {id}, "response_type": {"code"}, "redirect_uri": {redirect}, "scope": {"openid profile email offline_access resource.invoke " + planScope}, "resource": {config.OpenAI}, "state": {state}, "nonce": {nonce}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}, "ext_agent_host_id": {host}}
	if !reauth {
		params.Set("agent_name_hint", "GoHand")
	} else if prev.Email != "" {
		params.Set("login_hint", prev.Email)
	}
	open(base() + "/api/accounts/authorize?" + params.Encode())
	var q url.Values
	select {
	case q = <-reply:
	case <-time.After(10 * time.Minute):
		return nil, errors.New("timed out waiting for the browser sign-in")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		return nil, errors.New("ChatGPT sign-in was not completed")
	}
	issued := q.Get("client_id")
	if reauth {
		if issued != "" && issued != id {
			return nil, errors.New("the callback returned a different client ID than this registration; not saved")
		}
		issued = id
	} else if issued == "" || issued == dynamicClient {
		return nil, errors.New("registration incomplete: the callback did not contain an issued client ID")
	}
	token, err := exchange(ctx, url.Values{"grant_type": {"authorization_code"}, "client_id": {issued}, "code": {q.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "resource": {config.OpenAI}})
	if err != nil {
		return nil, exchangeError(err)
	}
	c, err := claims(token.IDToken, issued, nonce)
	if err != nil {
		return nil, err
	}
	if reauth && prev.Subject != "" && c.String("sub") != prev.Subject {
		return nil, errors.New("signed in as a different account; use `gohand auth chatgpt --new-account` to add it")
	}
	a := &Account{Subject: c.String("sub"), Email: c.String("email"), Issuer: base(), ClientID: issued, HostID: host}
	if err = a.apply(token); err != nil {
		return nil, err
	}
	// Do not replace a working sign-in with one that cannot bill the plan.
	if !a.Plan {
		return nil, errors.New("ChatGPT plan usage was not granted. Run `gohand auth chatgpt` again and allow it, or use `gohand auth openai`.")
	}
	return a, update(func(s *Store) error { s.Active = a.Subject; s.Accounts[a.Subject] = a; return nil })
}

func Logout(ctx context.Context) (bool, error) {
	ok := false
	err := update(func(s *Store) error {
		a := s.Account()
		if a == nil || a.Refresh == "" {
			ok = true
			return nil
		}
		defer a.clear()
		for attempt := 0; attempt < 3; attempt++ {
			var d obj.Object
			err := request(ctx, base()+"/.well-known/openid-configuration", nil, &d)
			if err == nil {
				endpoint := d.String("revocation_endpoint")
				if !strings.HasPrefix(endpoint, base()+"/") {
					break
				}
				err = request(ctx, endpoint, url.Values{"token": {a.Refresh}, "token_type_hint": {"refresh_token"}, "client_id": {a.ClientID}}, nil)
			}
			if err == nil {
				ok = true
				break
			}
			var e *oauthError
			if errors.As(err, &e) && e.Status < 500 {
				break
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
		}
		return nil
	})
	return ok, err
}
