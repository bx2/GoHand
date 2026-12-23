package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
)

func TestPreconnectContinuation(t *testing.T) {
	var frames atomic.Int32
	srv := socketServer(t, func(n int, req Item) Item {
		if n != 1 {
			t.Errorf("unexpected connection %d", n)
		}
		switch frames.Add(1) {
		case 1:
			if req["previous_response_id"] != nil || len(Text(req.Objects("input")[0]["content"])) != 256<<10 || req["service_tier"] != "fast" {
				t.Error("preconnection did not send the complete current request")
			}
		case 2:
			if req["previous_response_id"] != "r1" || len(req.Objects("input")) != 1 {
				t.Error("continuation lost after typing")
			}
		}
		return completed("r1", Assistant(config.Responses, "answer"))
	})
	cl, r := socketRequest(t, srv.URL)
	cl.Preconnect(t.Context(), r.Config, r.ID, 256<<10)
	first := cl.pendingSocket
	if first == nil {
		t.Fatal("preconnect not started")
	}
	for range 10 {
		cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	}
	if cl.pendingSocket != first {
		t.Fatal("multiple dials for one draft")
	}
	r.Config.Tier = "fast"
	r.Items = []Item{User(config.Responses, []Item{Input(strings.Repeat("q", 256<<10))})}
	advance(t, cl, &r)
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	if cl.pendingSocket != nil || cl.idleSocket == nil {
		t.Fatal("replaced a healthy continuation")
	}
	advance(t, cl, &r)
	if frames.Load() != 2 {
		t.Fatal(frames.Load())
	}
}

func TestPreconnectScope(t *testing.T) {
	for _, change := range []string{"credential", "kind", "session", "cache header", "endpoint"} {
		t.Run(change, func(t *testing.T) {
			opened := make(chan struct{})
			var dials atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := dials.Add(1)
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				if n == 1 {
					if r.Header.Get("Authorization") != "Bearer first" {
						t.Error("missing initial credential")
					}
					close(opened)
				}
				var body Item
				if ws.ReadJSON(&body) != nil {
					return
				}
				if n != 2 || body["previous_response_id"] != nil {
					t.Error("wrong handshake used for create", n)
				}
				if change == "credential" && r.Header.Get("Authorization") != "Bearer second" {
					t.Error("credential not rotated")
				}
				ws.WriteJSON(completed("ok", Assistant(config.Responses, "answer")))
			}))
			defer srv.Close()
			cl, r := socketRequest(t, srv.URL)
			r.Config.Auth, r.Config.KeyEnv = "api_key", "GOHAND_TEST_TOKEN"
			t.Setenv(r.Config.KeyEnv, "first")
			cl.Preconnect(t.Context(), r.Config, r.ID, 0)
			select {
			case <-opened:
			case <-time.After(2 * time.Second):
				t.Fatal("no handshake")
			}
			switch change {
			case "credential":
				t.Setenv(r.Config.KeyEnv, "second")
			case "kind":
				cl.Credentials = func(context.Context, config.Config, string) (string, string, error) { return "first", "chatgpt", nil }
			case "session":
				r.ID = "other"
			case "cache header":
				r.Config.Cache = false
			case "endpoint":
				r.Config.Base += "/v2"
			}
			advance(t, cl, &r)
			if dials.Load() != 2 {
				t.Fatal(dials.Load())
			}
		})
	}
}

func TestPreconnectFailureDoesNotDisableWebSockets(t *testing.T) {
	var dials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dials.Add(1) == 1 {
			http.Error(w, "upgrade refused", http.StatusBadRequest)
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var body Item
		if ws.ReadJSON(&body) == nil {
			ws.WriteJSON(completed("ok", Assistant(config.Responses, "answer")))
		}
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	var attempts, traces atomic.Int32
	cl.Listen = func(k string, d Item) {
		if k == "attempt" || k == "retry" || k == "transport_fallback" {
			attempts.Add(1)
		}
	}
	cl.Trace = func(body Item, _ string) {
		if body != nil {
			traces.Add(1)
		}
	}
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	p := cl.pendingSocket
	select {
	case <-p.ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("speculative failure not released")
	}
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	if attempts.Load() != 0 || traces.Load() != 0 || cl.wsOff != nil || cl.pendingSocket != p {
		t.Fatal("preconnect affected retry state, callbacks or cooldown")
	}
	advance(t, cl, &r)
	if attempts.Load() != 1 || traces.Load() != 1 || cl.wsOff != nil || dials.Load() != 2 {
		t.Fatal("submission did not take normal path")
	}
}

func TestPreconnectCancelDuringUpgrade(t *testing.T) {
	opened, closed := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(opened)
		select {
		case <-r.Context().Done():
			close(closed)
		case <-time.After(4 * time.Second):
		}
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("no handshake")
	}
	cl.Close()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("cancelled dial still waiting on HTTP upgrade")
	}
}

func TestPreconnectEligibility(t *testing.T) {
	cl, r := socketRequest(t, "http://127.0.0.1:1")
	c := r.Config
	c.Steering = nil
	cl.Preconnect(t.Context(), c, r.ID, 0)
	c.Steering = "off"
	cl.Preconnect(t.Context(), c, r.ID, 0)
	c.Steering, c.Provider = true, config.Chat
	cl.Preconnect(t.Context(), c, r.ID, 0)
	cl.wsOff = new(route(r.Config))
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	if cl.pendingSocket != nil || !cl.nextPreconnect.IsZero() {
		t.Fatal("unexpected speculative connection")
	}
}

func TestPreconnectStalledUpgrade(t *testing.T) {
	opened, closed := make(chan struct{}), make(chan struct{})
	var dials, frames atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dials.Add(1) == 1 {
			close(opened)
			select {
			case <-r.Context().Done():
				close(closed)
			case <-time.After(4 * time.Second):
			}
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var req Item
		if ws.ReadJSON(&req) == nil {
			frames.Add(1)
			ws.WriteJSON(completed("ok", Assistant(config.Responses, "answer")))
		}
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	cl.Preconnect(t.Context(), r.Config, r.ID, 0)
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("no handshake")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := cl.Do(ctx, r); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("stalled handshake not released")
	}
	if cl.pendingSocket != nil || cl.wsOff != nil || dials.Load() != 2 || frames.Load() != 1 {
		t.Fatal("stalled upgrade interfered with the real request")
	}
}
