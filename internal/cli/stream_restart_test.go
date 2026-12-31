package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/termui"
)

func TestInterruptedReplyAfterRetryAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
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
			ws.WriteJSON(Item{"type": "response.created", "response": Item{"id": "partial"}})
			ws.WriteJSON(Item{"type": "response.output_text.delta", "delta": "Abandoned answer "})
			ws.WriteJSON(Item{"type": "response.reasoning_summary_text.delta", "delta": "**Abandoned plan**"})
			return // Drop both the initial stream and its retry.
		}
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"Replacement answer"}`+"\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	u := sessionApp(t, srv.URL)
	defer u.interrupt()
	u.screen.Width, u.screen.Height = 90, 30
	u.opts.settings["thinking"] = "full"
	u.c.Steering, u.c.StreamRetries = true, 1
	if err := u.a.Update(u.c); err != nil {
		t.Fatal(err)
	}
	u.submit("question")
	var restarts []string
	for u.busy() {
		ev := nextUploadEvent(t, u)
		if ev.done != nil {
			ev.done()
			continue
		}
		u.observe(ev.kind, ev.data)
		switch ev.kind {
		case "retry", "transport_fallback":
			restarts = append(restarts, ev.kind)
			if got := visibleLines(u.conversation()); strings.Contains(got, "Abandoned") || strings.Contains(u.activity, "Abandoned") {
				t.Errorf("%s retained output: %q, activity %q", ev.kind, got, u.activity)
			}
		case "text":
			if ev.data["delta"] == "Replacement answer" {
				u.key(termui.Esc)
			}
		}
	}
	if strings.Join(restarts, ",") != "retry,transport_fallback" {
		t.Fatalf("unexpected stream restarts: %v", restarts)
	}
	var saved string
	for _, e := range u.s.Visible() {
		if e["type"] == "assistant" {
			saved = e.String("text")
		}
	}
	if got := visibleLines(u.conversation()); saved != "Replacement answer" || !strings.Contains(got, saved) || strings.Contains(got, "Abandoned") {
		t.Fatalf("interrupted reply: saved %q, displayed %q", saved, got)
	}
}
