package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBrokerCancelsDisconnectedCaller(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.String("method") == "tools/call" {
			close(started)
			<-r.Context().Done()
			close(cancelled)
			return
		}
		json.NewEncoder(w).Encode(Item{"id": req["id"], "result": Item{"tools": []Item{{"name": "next"}}}})
	}))
	defer server.Close()
	b, err := Bind(t.TempDir(), Servers{"editor": {Item: Item{"url": server.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.Start(t.Context())
	path := b.listener.Addr().String()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := remote(ctx, path, "editor", Item{"op": "call", "tool": "wait"}, time.Minute)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("request failed", err)
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	stop()
	if err := <-done; err == nil {
		t.Fatal("cancelled call succeeded")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request still running")
	}
	// Wait for the exchange to release the server slot before reusing it.
	slot := b.slots["editor"]
	slot.mu.Lock()
	slot.mu.Unlock()
	got, err := remote(t.Context(), path, "editor", Item{"op": "tools"}, 3*time.Second)
	if err != nil || len(got.Objects("tools")) != 1 {
		t.Fatal("server unavailable in same turn", got, err)
	}
}
