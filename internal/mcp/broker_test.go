package mcp

import (
	"context"
	"encoding/json"
	"fmt"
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
	// A following call can arrive while cancellation is still unwinding.
	got, err := remote(t.Context(), path, "editor", Item{"op": "tools"}, 3*time.Second)
	if err != nil || len(got.Objects("tools")) != 1 {
		t.Fatal("server unavailable in same turn", got, err)
	}
}

func TestBrokerSerializesLiveCallsOnly(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	received := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req Item
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		name := req.Get("params").String("name")
		if req.String("method") == "tools/call" {
			received <- name
			if name == "first" {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
		}
		json.NewEncoder(w).Encode(Item{"id": req["id"], "result": Item{"name": name}})
	}))
	defer server.Close()
	b, err := Bind(t.TempDir(), Servers{"editor": {Item: Item{"url": server.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.Start(t.Context())
	path := b.listener.Addr().String()
	call := func(ctx context.Context, name string, timeout time.Duration) <-chan error {
		done := make(chan error, 1)
		go func() {
			got, err := remote(ctx, path, "editor", Item{"op": "call", "tool": name}, timeout)
			if err == nil && got.String("name") != name {
				err = fmt.Errorf("%s received %v", name, got)
			}
			done <- err
		}()
		return done
	}
	first := call(t.Context(), "first", 5*time.Second)
	select {
	case <-started:
	case err := <-first:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("first call never arrived")
	}
	second := call(t.Context(), "second", 5*time.Second)
	stopped, cancel := context.WithCancel(t.Context())
	defer cancel()
	aborted := call(stopped, "cancelled", 5*time.Second)
	if err := <-call(t.Context(), "expired", 80*time.Millisecond); err == nil {
		t.Error("expired request succeeded")
	}
	cancel()
	if err := <-aborted; err == nil {
		t.Error("cancelled request succeeded")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal("lost concurrent caller:", err)
	}
	if err := <-call(t.Context(), "last", time.Second); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first", "second", "last"} {
		if got := <-received; got != want {
			t.Fatalf("unexpected dispatch %q, want %q", got, want)
		}
	}
}

func TestSubagentEditorServers(t *testing.T) {
	root := t.TempDir()
	b, err := Bind(root, Servers{"editor": {Item: Item{"url": "https://example.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	servers := Servers{}
	if err := SessionServers(root+"/agents/12345678/agents/87654321", servers); err != nil || servers["editor"].String("_socket") != b.listener.Addr().String() {
		t.Fatal(err, servers)
	}
}
