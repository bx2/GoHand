package model

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/obj"
)

type Client struct {
	Trace          func(Item, string)
	HTTP           *http.Client
	Listen         Listener
	Credentials    func(context.Context, config.Config, string) (string, string, error)
	Kind           string
	Steering       Steering
	idleSocket     *socketSession
	pendingSocket  *preconnection
	nextPreconnect time.Time
	// A rejected upgrade or parameter applies only to the route that
	// rejected it, not to the next model used by the same client.
	wsOff, noStreamOptions *transportRoute
}

type transportRoute struct {
	base, model, auth, keyEnv, scope string
}

func route(c config.Config) transportRoute {
	return transportRoute{c.Base, c.Model, c.Auth, c.KeyEnv, c.OptionScope}
}

func (r *transportRoute) matches(c config.Config) bool {
	return r != nil && *r == route(c)
}

func NewClient() *Client {
	return &Client{HTTP: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, Credentials: auth.Token}
}

func statusError(resp *http.Response) *Failure {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	e := failure(resp.StatusCode, string(b))
	after := resp.Header.Get("Retry-After")
	scale := float64(time.Second)
	if after == "" {
		after = resp.Header.Get("retry-after-ms")
		scale = float64(time.Millisecond)
	}
	if s, err := strconv.ParseFloat(after, 64); err == nil && s >= 0 {
		d := time.Duration(s * scale)
		if d >= 0 {
			e.RetryAfter = &d
		}
	} else if at, err := http.ParseTime(after); err == nil {
		d := max(time.Duration(0), time.Until(at))
		e.RetryAfter = &d
	}
	return e
}

func idle(c config.Config) time.Duration {
	if c.IdleMS <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(c.IdleMS) * time.Millisecond
}

type activityReader struct {
	io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r activityReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

var errStalled = errors.New("the service did not answer in time")

func (cl *Client) post(ctx context.Context, r Request, endpoint string, headers http.Header, body Item) (Result, error) {
	b, err := obj.JSON(body, "")
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(b))
	if err != nil {
		return Result{}, err
	}
	req.Header = headers
	timeout := idle(r.Config)
	timer := time.AfterFunc(timeout, func() { cancel(errStalled) })
	defer timer.Stop()
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		if reason := context.Cause(ctx); reason != nil {
			return Result{}, reason
		}
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return Result{}, statusError(resp)
	}
	// ChatGPT streams without a Content-Type. Some compatible services
	// answer a streaming request with a single JSON object instead.
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	sse := strings.Contains(ctype, "event-stream") || body.Bool("stream") && !strings.Contains(ctype, "json")
	data, err := decode(activityReader{resp.Body, timer, timeout}, r.Config.Provider, sse, cl.Listen)
	if cause := context.Cause(ctx); cause != nil {
		return Result{}, cause
	}
	if err != nil {
		// Once headers arrive, a reset interrupts the stream. It must not
		// consume request retries or enter the wait-for-network loop.
		if connectionFailure(err) {
			return Result{}, io.ErrUnexpectedEOF
		}
		return Result{}, err
	}
	return r.digest(cl.Kind == "chatgpt", data), nil
}

// Trace the actual request body, including a WebSocket continuation or a
// full-context replay, never handshake headers or credentials.
func (cl *Client) traced(body Item, send func() (Result, error)) (Result, error) {
	if cl.Trace == nil {
		return send()
	}
	cl.Trace(body, "")
	result, err := send()
	status := result.Status
	if err != nil {
		status = "failed"
		var e *Failure
		if errors.As(err, &e) {
			status = fmt.Sprintf("HTTP %d", e.Status)
		}
	}
	cl.Trace(nil, status)
	return result, err
}

// The handshake uses the same endpoint and headers before and after submission.
func requestTarget(c config.Config, id, token string) (string, http.Header) {
	endpoint := strings.TrimRight(c.Base, "/")
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("User-Agent", "gohand/"+config.Version)
	if token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	if c.Provider == config.Chat {
		endpoint += "/chat/completions"
		if Router(c) {
			headers.Set("x-session-id", files.UUID(id))
		}
	} else {
		endpoint += "/responses"
		if c.Cache {
			headers.Set("session_id", files.UUID(id))
		}
	}
	return endpoint, headers
}

func (cl *Client) once(ctx context.Context, r Request, token string) (Result, error) {
	c := r.Config
	endpoint, headers := requestTarget(c, r.ID, token)
	if cl.useWS(r) {
		out, err := cl.socket(ctx, r, endpoint, headers)
		if !errors.Is(err, errUpgrade) || ctx.Err() != nil {
			return out, err
		}
		cl.fallback(c, err.Error())
	}
	cl.Close()
	body := r.Body(cl.Kind == "chatgpt", cl.noStreamOptions.matches(c))
	return cl.traced(body, func() (Result, error) { return cl.post(ctx, r, endpoint, headers, body) })
}

func connectionFailure(err error) bool {
	var dns *net.DNSError
	return errors.As(err, &dns) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)
}

func refusedHere(c config.Config, err error) bool {
	h := host(c.Base)
	return errors.Is(err, syscall.ECONNREFUSED) && (h == "localhost" || h == "::1" || h == "0.0.0.0" || strings.HasPrefix(h, "127."))
}

func toFailure(c config.Config, err error) *Failure {
	var e *Failure
	if errors.As(err, &e) {
		return e
	}
	switch {
	case errors.Is(err, errMalformed):
		return failure(200, err.Error())
	case refusedHere(c, err):
		return failure(0, "nothing is listening at "+strings.Split(strings.TrimPrefix(strings.TrimPrefix(c.Base, "http://"), "https://"), "/")[0]+" (the connection was refused). That address is on this machine: start the server there, or point api_base at the right port. Not retried for longer, because waiting does not start a server")
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return failure(0, "the connection was cut before the reply was finished")
	}
	return failure(0, err.Error())
}

func retryDelay(attempt int) time.Duration {
	return time.Duration(float64(200*time.Millisecond) * math.Exp2(float64(min(attempt, 32))) * (0.9 + 0.2*rand.Float64()))
}

// Do retries requests that failed before a reply separately from failed
// streams. A configured budget caps cumulative waits, never generation time.
// Earlier includes usage from completed responses even if a later one failed.
func (cl *Client) Do(ctx context.Context, r Request) (result Result, err error) {
	var earlier []Item
	defer func() {
		if len(earlier) != 0 {
			result.Earlier = append(earlier, result.Earlier...)
		}
	}()
	c := r.Config
	if r.Steerable {
		// If a successor stream drops, retry with its committed user input.
		// Don't mutate the agent's transcript or replay a steer as a new turn.
		notify := r.OnSteer
		r.Items = slices.Clip(r.Items)
		r.OnSteer = func(m Steer) {
			r.Items = append(r.Items, m.user())
			if notify != nil {
				notify(m)
			}
		}
	}
	var waited time.Duration
	var streamTries, requestTries, connections int
	var rejected string
	refreshed, malformed := false, false
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		token, kind, err := cl.Credentials(ctx, c, rejected)
		cl.Kind = kind
		if err != nil {
			return Result{}, err
		}
		if rejected != "" {
			rejected = ""
			cl.Listen.emit("retry", Item{"layer": "auth", "attempt": 1, "max_retries": 1, "wait_s": 0, "status": 401, "reason": "HTTP 401"})
		}
		// Set this once per task, not once per HTTP attempt. The caller
		// persists it for subsequent tool turns and session recovery.
		if kind == "chatgpt" && c.Persistent() && r.Deadline.IsZero() {
			r.Deadline = time.Now().Add(24 * time.Hour)
		}
		cl.Listen.emit("attempt", Item{"auth": kind, "deadline": r.Deadline.Unix(), "completed": len(earlier)})
		out, err := cl.once(ctx, r, token)
		if err == nil {
			return out, nil
		}
		earlier = append(earlier, out.Earlier...)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		e := toFailure(c, err)
		e.Waited = waited
		if e.Status == 401 && kind == "chatgpt" && !refreshed {
			refreshed = true
			rejected = token
			continue
		}
		if c.Provider == config.Chat && c.Stream && !cl.noStreamOptions.matches(c) && e.Status == 400 && strings.Contains(e.Body, "stream_options") {
			cl.noStreamOptions = new(route(c))
			continue
		}
		var cert *tls.CertificateVerificationError
		if e.permanent() || errors.As(err, &cert) {
			return Result{}, e
		}
		if errors.Is(err, errMalformed) {
			if malformed {
				return Result{}, e
			}
			malformed = true
		}
		local := refusedHere(c, err)
		requestLimit := min(c.RequestRetries, 100)
		if local {
			requestLimit = min(2, requestLimit)
		}
		layer := "stream"
		attempt, limit := streamTries, min(c.StreamRetries, 100)
		switch {
		case (e.Status >= 500 || connectionFailure(err)) && requestTries < requestLimit:
			layer = "request"
			attempt, limit = requestTries, requestLimit
			requestTries++
		case local:
			return Result{}, e
		case connectionFailure(err) && c.Unbounded:
			layer = "connection"
			attempt, limit = connections, -1
			connections++
			requestTries = 0
		case e.Status == 200 || e.Status == 0 || e.Status == 408 || e.Status == 409 || e.Status == 429 && (e.Code == "rate_limit_exceeded" || e.Code == "rate_limit_error") || (e.Status == 429 || e.Status >= 500) && e.RetryAfter != nil:
			if (e.Code == "server_overloaded" || e.Code == "policy_capacity_unavailable") && e.RetryAfter == nil {
				return Result{}, e
			}
			if streamTries >= limit {
				if cl.useWS(r) {
					cl.fallback(c, e.Detail)
					streamTries = 0
					requestTries = 0
					continue
				}
				return Result{}, e
			}
			streamTries++
			requestTries = 0
		default:
			return Result{}, e
		}
		wait := retryDelay(attempt)
		if layer == "connection" {
			wait = min(60*time.Second, 5*time.Second<<min(attempt, 4))
		}
		if e.RetryAfter != nil {
			wait = *e.RetryAfter
		}
		if c.Budget != nil && waited.Seconds()+wait.Seconds() > *c.Budget {
			return Result{}, e
		}
		reason := e.Detail
		if e.Status >= 400 {
			reason = fmt.Sprintf("HTTP %d", e.Status)
		} else if e.Status == 200 {
			reason = "the stream failed (" + e.Code + ")"
		}
		cl.Listen.emit("retry", Item{"layer": layer, "attempt": attempt + 1, "max_retries": limit, "wait_s": wait.Seconds(), "status": e.Status, "reason": reason, "detail": e.Detail, "waiting_for_network": layer == "connection", "retry_at": float64(time.Now().Add(wait).UnixMilli()) / 1000})
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(wait):
			waited += wait
		}
	}
}
