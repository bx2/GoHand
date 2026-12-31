package model

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/obj"
)

// reply runs once per response.create; returning nil drops the connection.
func socketServer(t *testing.T, reply func(int, Item) Item) *httptest.Server {
	t.Helper()
	var connections atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		n := int(connections.Add(1))
		for {
			var req Item
			if ws.ReadJSON(&req) != nil {
				return
			}
			event := reply(n, req)
			if event == nil || ws.WriteJSON(event) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func completed(id string, output ...Item) Item {
	return Item{"type": "response.completed", "response": Item{"id": id, "status": "completed", "output": output}}
}

func socketRequest(t *testing.T, url string) (*Client, Request) {
	t.Helper()
	r := request(t, config.Responses, url)
	r.Config.Steering, r.Steerable = true, true
	r.Config.IdleMS, r.Config.StreamRetries, r.Config.RequestRetries = 3000, 0, 0
	cl := NewClient()
	t.Cleanup(cl.Close)
	return cl, r
}

func advance(t *testing.T, cl *Client, r *Request) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := cl.Do(ctx, *r)
	if err != nil {
		t.Fatal(err)
	}
	r.Items = append(r.Items, result.Items...)
	r.Items = append(r.Items, User(config.Responses, []Item{Input("next")}))
}

func TestSocketContinuation(t *testing.T) {
	type received struct {
		conn int
		body Item
	}
	calls := make(chan received, 10)
	srv := socketServer(t, func(n int, req Item) Item {
		calls <- received{n, req}
		return completed("r1", Item{"type": "reasoning", "id": "rs", "encrypted_content": "opaque"}, Assistant(config.Responses, "answer").With(Item{"id": "msg", "status": "completed"}))
	})
	cl, r := socketRequest(t, srv.URL)
	token := "fixture-key"
	cl.Credentials = func(context.Context, config.Config, string) (string, string, error) { return token, "api_key", nil }
	check := func(conn int, delta bool) {
		t.Helper()
		want := r.Body(false, false).Objects("input")
		advance(t, cl, &r)
		got := <-calls
		var previous any
		if delta {
			previous = "r1"
			want = want[len(want)-1:]
		}
		if got.body.String("type") != "response.create" || got.body["store"] != false || got.body["stream"] != nil || got.body["background"] != nil {
			t.Fatal("invalid WebSocket request", got.body)
		}
		if got.conn != conn || got.body["previous_response_id"] != previous || obj.Compact(got.body["input"]) != obj.Compact(want) {
			t.Fatalf("connection %d, previous=%v, got %s want %s", got.conn, got.body["previous_response_id"], obj.Compact(got.body["input"]), obj.Compact(want))
		}
	}
	check(1, false)
	check(1, true)
	// Same-length edits to an earlier nested map must invalidate the chain.
	r.Items[0].Objects("content")[0]["text"] = "HELLO"
	check(1, false)
	check(1, true)
	r.Items = r.Items[:1]
	check(1, false)
	r.Config.Tier = "fast"
	check(2, false)
	token = "refreshed-key"
	check(3, false)
	r.ID = "different-session"
	check(4, false)
	r.Config.Model = "other-model"
	check(5, false)
	r.Config.KeepReasoning = false
	check(6, false)
	check(7, false)
}

func TestSocketUnauthorizedRefreshesChatGPTToken(t *testing.T) {
	srv := socketServer(t, func(n int, _ Item) Item {
		if n == 1 {
			return Item{"type": "error", "status": 401, "error": Item{"code": "authentication_error", "message": "expired"}}
		}
		return completed("retry", Assistant(config.Responses, "ok"))
	})
	cl, r := socketRequest(t, srv.URL)
	refreshed := false
	cl.Credentials = func(_ context.Context, _ config.Config, rejected string) (string, string, error) {
		if rejected == "" {
			return "first", "chatgpt", nil
		}
		if rejected != "first" || refreshed {
			t.Fatal("unexpected token refresh")
		}
		refreshed = true
		return "second", "chatgpt", nil
	}
	advance(t, cl, &r)
	if !refreshed || cl.wsOff != nil {
		t.Fatal("expected a WebSocket retry with refreshed credentials")
	}
}

func TestSocketErrorStatus(t *testing.T) {
	for _, tc := range []struct {
		status any
		want   int
	}{
		{401, 401}, {503, 503}, {nil, 200}, {"401", 200}, {401.5, 200}, {399, 200}, {600, 200},
	} {
		srv := socketServer(t, func(_ int, _ Item) Item {
			return Item{"type": "error", "status": tc.status, "error": Item{"code": "test_error"}}
		})
		cl, r := socketRequest(t, srv.URL)
		_, err := cl.once(t.Context(), r, "")
		var f *Failure
		if !errors.As(err, &f) || f.Status != tc.want || f.Code != "test_error" {
			t.Errorf("frame status %#v: want %d, got %#v", tc.status, tc.want, err)
		}
	}
}

func TestSSEErrorKeepsHTTPStatus(t *testing.T) {
	_, err := decode(strings.NewReader(`data: {"type":"error","status":401,"error":{"code":"authentication_error"}}`), config.Responses, true, nil)
	var f *Failure
	if !errors.As(err, &f) || f.Status != 200 {
		t.Fatalf("unexpected SSE failure: %#v", err)
	}
}

func TestSocketRecovery(t *testing.T) {
	for _, code := range []string{"previous_response_not_found", "websocket_connection_limit_reached", "disconnect"} {
		t.Run(code, func(t *testing.T) {
			var calls atomic.Int32
			srv := socketServer(t, func(n int, req Item) Item {
				switch calls.Add(1) {
				case 1:
					return completed("r1", Assistant(config.Responses, "one"))
				case 2:
					if n != 1 || req["previous_response_id"] != "r1" {
						t.Error(n, req["previous_response_id"])
					}
					if code == "disconnect" {
						return nil
					}
					return Item{"type": "error", "status": 400, "error": Item{"type": "invalid_request_error", "code": code}}
				case 3:
					items := req.Objects("input")
					if n != 2 || req["previous_response_id"] != nil || len(items) != 3 || Text(items[1]["content"]) != "one" {
						t.Error(n, items)
					}
					return completed("r2", Assistant(config.Responses, "two"))
				case 4:
					if n != 2 || req["previous_response_id"] != "r2" || len(req.Objects("input")) != 1 {
						t.Error(n, req["previous_response_id"])
					}
					return completed("r3", Assistant(config.Responses, "three"))
				}
				t.Error("unexpected replay")
				return nil
			})
			cl, r := socketRequest(t, srv.URL)
			for range 3 {
				advance(t, cl, &r)
			}
			if calls.Load() != 4 || cl.wsOff != nil {
				t.Fatal(calls.Load(), cl.wsOff)
			}
		})
	}
}

func TestSocketCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	srv := socketServer(t, func(n int, req Item) Item {
		switch calls.Add(1) {
		case 1:
			return completed("r1", Assistant(config.Responses, "ok"))
		case 2:
			return Item{"type": "response.created", "response": Item{"id": "interrupted"}}
		case 3:
			if n != 2 || req["previous_response_id"] != nil || len(req.Objects("input")) != 3 {
				t.Error(n, req["input"])
			}
			return completed("r3", Assistant(config.Responses, "ok"))
		}
		t.Error("unexpected retry")
		return nil
	})
	cl, r := socketRequest(t, srv.URL)
	advance(t, cl, &r)
	cl.Listen = func(k string, d Item) {
		if k == "response.created" {
			cancel()
		}
	}
	if _, err := cl.Do(ctx, r); !errors.Is(err, context.Canceled) || cl.Steering.Active() {
		t.Fatal(err)
	}
	advance(t, cl, &r)
}

func TestSocketIdleLifecycle(t *testing.T) {
	ping := make(chan struct{})
	pong := make(chan struct{}, 1)
	closed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer close(closed)
		defer ws.Close()
		ws.SetPongHandler(func(data string) error {
			if data == "idle" {
				pong <- struct{}{}
			}
			return nil
		})
		var req Item
		if err := ws.ReadJSON(&req); err != nil {
			t.Error(err)
			return
		}
		ws.WriteJSON(completed("r1", Assistant(config.Responses, "ok")))
		select {
		case <-ping:
		case <-t.Context().Done():
			return
		}
		if err := ws.WriteControl(websocket.PingMessage, []byte("idle"), time.Now().Add(time.Second)); err != nil {
			t.Error(err)
			return
		}
		ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		ws.ReadMessage()
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	advance(t, cl, &r)
	close(ping)
	select {
	case <-pong:
	case <-time.After(2 * time.Second):
		t.Fatal("no pong while running a tool")
	}
	cl.Close()
	cl.Close()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not retire idle socket")
	}
}

func TestIdleExpiryReleasesOversizedSocket(t *testing.T) {
	srv := socketServer(t, func(int, Item) Item {
		return completed("r1", Assistant(config.Responses, "ok"))
	})
	cl, r := socketRequest(t, srv.URL)
	r.Config.IdleMS = 60_000
	r.Items = []Item{User(config.Responses, []Item{Input(strings.Repeat("q", pooledWriteSize))})}
	advance(t, cl, &r)
	s := cl.idleSocket
	if s == nil || s.capacity <= pooledWriteSize {
		t.Fatal("expected an oversized continuation socket")
	}
	advance(t, cl, &r)
	if cl.idleSocket != s {
		t.Fatal("small follow-up did not reuse the socket")
	}

	s.timer.Reset(0)
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("idle socket did not close")
	}
	if cl.idleSocket != nil && cl.idleSocket.conn != nil {
		t.Fatalf("client retained expired socket with %d-byte write buffer", s.capacity)
	}
}

func TestSocketStreamFailuresUseNormalRetryPolicy(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		for {
			var req Item
			if ws.ReadJSON(&req) != nil {
				return
			}
			switch calls.Add(1) {
			case 1, 3:
				ws.WriteJSON(completed("r1", Assistant(config.Responses, "one")))
				continue
			case 2:
				ws.WriteMessage(websocket.TextMessage, []byte(`{"type":`))
				return
			}
			ws.WriteJSON(Item{"type": "response.output_text.delta", "delta": "partial"})
			ws.WriteJSON(Item{"type": "error", "error": Item{"code": "websocket_connection_limit_reached"}})
			return
		}
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	advance(t, cl, &r)
	// once must not transparently retry a malformed event or duplicate
	// published output. Do owns the configured stream retries and notices.
	if _, err := cl.once(t.Context(), r, ""); !errors.Is(err, errMalformed) || calls.Load() != 2 || cl.idleSocket != nil {
		t.Fatal(calls.Load(), err)
	}
	advance(t, cl, &r)
	if _, err := cl.once(t.Context(), r, ""); err == nil || calls.Load() != 4 || cl.idleSocket != nil {
		t.Fatal(calls.Load(), err)
	}
}

func TestSocketFallbackUsesFullContext(t *testing.T) {
	var upgrades atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			if upgrades.Add(1) > 1 {
				http.Error(w, "upgrade refused", http.StatusMethodNotAllowed)
				return
			}
			ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			var req Item
			if err := ws.ReadJSON(&req); err != nil {
				t.Error(err)
				return
			}
			ws.WriteJSON(completed("r1", Assistant(config.Responses, "answer")))
			return
		}
		var body Item
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["previous_response_id"] != nil || body["type"] != nil || !body.Bool("stream") || len(body.Objects("input")) < 3 {
			t.Error(body, err)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(completed("r2", Assistant(config.Responses, "ok"))["response"])
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	for range 3 {
		advance(t, cl, &r)
	}
	if upgrades.Load() != 2 || !cl.wsOff.matches(r.Config) {
		t.Fatal(upgrades.Load(), cl.wsOff)
	}
}

func TestPersistentPrefixOnEffortSwitch(t *testing.T) {
	sent := make(chan Item, 8)
	srv := socketServer(t, func(_ int, req Item) Item {
		sent <- req
		return completed("r1", Assistant(config.Responses, "working").With(Item{"id": "message", "phase": "commentary"}))
	})
	cl, r := socketRequest(t, srv.URL)
	cl.Credentials = func(context.Context, config.Config, string) (string, string, error) {
		return "fixture-key", "chatgpt", nil
	}
	r.Config.Model, r.Config.Effort = config.PersistentModel, "persistent"
	advance(t, cl, &r)
	first := <-sent
	r.PersistentPrefix = true
	r.Config.Effort = "medium"
	advance(t, cl, &r)
	ordinary := <-sent
	input := ordinary.Objects("input")
	if ordinary["previous_response_id"] != nil || ordinary["instructions"] != r.Prompt || ordinary.Get("reasoning")["effort"] != "medium" || len(input) != 3 || input[1]["phase"] != "commentary" || input[1]["id"] != nil {
		t.Fatal(ordinary)
	}
	if obj.Compact(first["tools"]) != obj.Compact(ordinary["tools"]) || len(ordinary.Objects("tools")) != len(r.Tools)+1 || ordinary.Objects("tools")[len(r.Tools)]["name"] != "clock" {
		t.Fatal("tool prefix changed")
	}
	choice := ordinary.Get("tool_choice")
	refs := choice.Objects("tools")
	if choice["type"] != "allowed_tools" || choice["mode"] != "auto" || len(refs) != len(r.Tools) {
		t.Fatal(choice)
	}
	for i, ref := range refs {
		if ref["type"] != "function" || ref["name"] != r.Tools[i]["name"] || ref["name"] == "clock" || len(ref) != 2 {
			t.Fatal(ref)
		}
	}
	advance(t, cl, &r)
	if delta := <-sent; delta["previous_response_id"] != "r1" || len(delta.Objects("input")) != 1 {
		t.Fatal(delta)
	}
	r.Config.Effort = "persistent"
	advance(t, cl, &r)
	again := <-sent
	input = again.Objects("input")
	if again["previous_response_id"] != nil || again["tool_choice"] != nil || obj.Compact(again["tools"]) != obj.Compact(first["tools"]) || len(input) != 7 || input[3]["phase"] != "commentary" || input[5]["phase"] != "commentary" || again.Get("reasoning")["effort"] != "disabled" {
		t.Fatal(again)
	}
}

func TestFallbackDoesNotDisableNewEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "upgrade refused", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(completed("r1", Assistant(config.Responses, "ok"))["response"])
	}))
	defer srv.Close()
	cl, r := socketRequest(t, srv.URL)
	advance(t, cl, &r)
	if cl.useWS(r) {
		t.Fatal("fallback not remembered")
	}
	cl.Close()
	r.Config.Base = socketServer(t, func(_ int, _ Item) Item { return completed("r2", Assistant(config.Responses, "ok")) }).URL
	if !cl.useWS(r) {
		t.Fatal("new endpoint inherited WebSocket fallback")
	}
	advance(t, cl, &r)
}
