package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/files"
	"gohand/internal/model"
	"gohand/internal/obj"
	"gohand/internal/session"
	"gohand/internal/termui"
)

// A pong proves the handshake finished and the socket reader is running
// before Enter. The only application message must contain the final edit.
func TestPreconnectDraft(t *testing.T) {
	var dials atomic.Int32
	pong := make(chan struct{}, 2)
	requests := make(chan Item, 3)
	closed := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/responses" || r.Header.Get("session_id") == "" || r.ContentLength != 0 || strings.Contains(obj.Compact(r.Header), "DRAFT") {
			t.Error("unexpected handshake metadata")
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { ws.Close(); closed <- struct{}{} }()
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		ws.SetPongHandler(func(string) error { pong <- struct{}{}; return nil })
		if err := ws.WriteMessage(websocket.PingMessage, []byte("ready")); err != nil {
			t.Error(err)
			return
		}
		for {
			var req Item
			if ws.ReadJSON(&req) != nil {
				return
			}
			requests <- req
			if ws.WriteJSON(Item{"type": "response.completed", "response": Item{"id": "resp1", "status": "completed", "output": []Item{model.Assistant(config.Responses, "ok")}}}) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	u.c.Steering = true
	if err := u.a.Update(u.c); err != nil {
		t.Fatal(err)
	}
	defer u.a.Client.Close()
	defer u.interrupt()
	u.opts.settings["request_prewarm"] = true
	u.opts.settings["prompt_cache_prewarm"] = true
	before := files.Text(u.s.File(session.HistoryFile))
	u.handleKeys([]string{"D", "R", "A", "F", "T"})
	select {
	case <-pong:
	case <-time.After(3 * time.Second):
		t.Fatal("no handshake while typing")
	}
	u.handleKeys([]string{"?"})
	if len(requests) != 0 || len(u.events) != 0 || u.busy() || u.a.Client.Steering.Active() || files.Text(u.s.File(session.HistoryFile)) != before {
		t.Fatal("draft started a model call or changed history")
	}
	u.handleKeys([]string{"\x15", termui.Paste + "final prompt"})
	if u.editor.Text != "final prompt" {
		t.Fatal(u.editor.Text)
	}
	u.handleKeys([]string{termui.Enter})
	deadline := time.After(5 * time.Second)
	for u.busy() {
		select {
		case ev := <-u.events:
			if ev.done != nil {
				ev.done()
			} else {
				u.observe(ev.kind, ev.data)
			}
		case <-deadline:
			t.Fatal("turn stalled")
		}
	}
	if dials.Load() != 1 || len(requests) != 1 || u.s.State.Calls != 1 {
		t.Fatalf("dials=%d frames=%d calls=%d", dials.Load(), len(requests), u.s.State.Calls)
	}
	req := <-requests
	if req["generate"] != nil || req["prompt_cache_options"] != nil || len(req.Objects("input")) != 1 {
		t.Fatal("legacy settings must not change the first request")
	}
	if req["type"] != "response.create" || req["previous_response_id"] != nil || !strings.Contains(obj.Compact(req["input"]), "final prompt") || strings.Contains(obj.Compact(req), "DRAFT") || strings.Contains(files.Text(u.s.File(session.HistoryFile)), "DRAFT") {
		t.Fatal("wrong request or draft in history")
	}
	// Clearing a later draft must not discard a valid continuation.
	u.handleKeys([]string{"y"})
	u.handleKeys([]string{"\x03"})
	if dials.Load() != 1 || len(closed) != 0 {
		t.Fatal("draft displaced a healthy connection")
	}
}

func TestPreconnectDraftCleanup(t *testing.T) {
	for _, action := range []string{"clear", "session switch", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			opened, closed := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.Close()
				close(opened)
				if _, _, err := ws.ReadMessage(); err == nil {
					t.Error("abandoned draft sent data")
				}
				close(closed)
			}))
			defer srv.Close()
			u := sessionApp(t, srv.URL)
			u.c.Steering = true
			if err := u.a.Update(u.c); err != nil {
				t.Fatal(err)
			}
			defer u.a.Client.Close()
			u.handleKeys([]string{"x"})
			select {
			case <-opened:
			case <-time.After(2 * time.Second):
				t.Fatal("no preconnection")
			}
			switch action {
			case "clear":
				u.handleKeys([]string{"\x03"})
			case "session switch":
				u.submit("/new")
			case "shutdown":
				u.a.Client.Close()
			}
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("unused socket not released")
			}
		})
	}
}

func TestPreconnectSkipsLocalInput(t *testing.T) {
	opened := make(chan struct{}, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opened <- struct{}{}
		http.Error(w, "no upgrade expected", http.StatusBadRequest)
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	u.c.Steering = true
	if err := u.a.Update(u.c); err != nil {
		t.Fatal(err)
	}
	defer u.a.Client.Close()
	for _, text := range []string{"  ", "/status", "!ls", "!!private"} {
		u.handleKeys([]string{termui.Paste + text})
		u.handleKeys([]string{"\x03"})
	}
	u.ask("Key", "", "", true, func(string) {})
	u.handleKeys([]string{"s", "e", "c", "r", "e", "t"})
	u.handleKeys([]string{termui.Esc})
	u.cancel = func() {}
	u.handleKeys([]string{"x"})
	u.cancel = nil
	u.opts.settings["preconnect"] = false
	u.handleKeys([]string{"y"})
	select {
	case <-opened:
		t.Fatal("local input, a busy turn or opt-out opened a connection")
	case <-time.After(100 * time.Millisecond):
	}
}
