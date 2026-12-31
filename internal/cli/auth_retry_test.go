package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/termui"
)

func TestInterruptAfterWebSocketTokenRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := ws.ReadMessage(); err != nil {
			t.Error(err)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer first":
			ws.WriteJSON(Item{"type": "response.output_text.delta", "delta": "Discarded answer "})
			ws.WriteJSON(Item{"type": "response.reasoning_summary_text.delta", "delta": "**Discarded plan**"})
			ws.WriteJSON(Item{"type": "error", "status": 401, "error": Item{"code": "authentication_error"}})
		case "Bearer second":
			ws.WriteJSON(Item{"type": "response.output_text.delta", "delta": "New answer"})
			ws.ReadMessage() // Keep the response open until interrupted.
		default:
			t.Error("unexpected credential")
		}
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	defer u.interrupt()
	u.screen.Width, u.screen.Height = 90, 30
	u.c.Steering = true
	if err := u.a.Update(u.c); err != nil {
		t.Fatal(err)
	}
	u.a.Client.Credentials = func(_ context.Context, _ config.Config, rejected string) (string, string, error) {
		if rejected == "first" {
			return "second", "chatgpt", nil
		}
		return "first", "chatgpt", nil
	}
	u.submit("question")
	for u.busy() {
		ev := nextUploadEvent(t, u)
		if ev.done != nil {
			ev.done()
			continue
		}
		u.observe(ev.kind, ev.data)
		if ev.kind == "text" && ev.data["delta"] == "New answer" {
			if u.reasoning != "" {
				t.Errorf("stale reasoning after refresh: %q", u.reasoning)
			}
			u.key(termui.Esc)
		}
	}
	var saved string
	for _, e := range u.s.Visible() {
		if e["type"] == "assistant" {
			saved = e.String("text")
		}
	}
	if got := visibleLines(u.conversation()); saved != "New answer" || !strings.Contains(got, saved) || strings.Contains(got, "Discarded") {
		t.Fatalf("interrupted reply: saved %q, displayed %q", saved, got)
	}
}
