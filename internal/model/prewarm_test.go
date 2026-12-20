package model

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"gohand/internal/config"
	"gohand/internal/obj"
)

func TestRequestWarmupRecovery(t *testing.T) {
	for _, reason := range []string{"rejected", "unexpected output", "no id", "stale id", "settings changed", "stalled"} {
		t.Run(reason, func(t *testing.T) {
			seen := make(chan struct{})
			var attempts atomic.Int32
			srv := socketServer(t, func(n int, req Item) Item {
				if n == 1 && req["generate"] == false {
					close(seen)
					switch reason {
					case "rejected":
						return Item{"type": "error", "status": 400}
					case "unexpected output":
						return completed("bad", Item{"type": "function_call", "name": "bash"})
					case "no id":
						return completed("")
					case "stalled":
						return Item{"type": "response.created", "response": Item{"id": "partial"}}
					}
					return completed("ready")
				}
				if n == 1 && reason == "stale id" && req["previous_response_id"] == "ready" {
					return Item{"type": "error", "status": 400, "error": Item{"code": "previous_response_not_found"}}
				}
				if n != 2 || req["previous_response_id"] != nil || req["generate"] != nil || len(req.Objects("input")) != 1 || Text(req.Objects("input")[0]["content"]) != "hello" {
					t.Error("expected complete replay on a fresh socket", n, req["previous_response_id"])
				}
				return completed("real", Assistant(config.Responses, "response"))
			})
			cl, r := socketRequest(t, srv.URL)
			cl.Listen = func(k string, d Item) {
				switch k {
				case "attempt":
					attempts.Add(1)
				case "response.created", "retry", "transport_fallback", "tool_preview":
					t.Error("speculative event leaked", k)
				}
			}
			cl.Prewarm(t.Context(), r.Config, r.ID, 0, Warmup{Instructions: r.Prompt, Tools: r.Tools, Request: true})
			select {
			case <-seen:
			case <-time.After(2 * time.Second):
				t.Fatal("no warmup")
			}
			if reason == "settings changed" {
				r.Prompt = "changed"
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, err := cl.Do(ctx, r)
			if err != nil || out.Text != "response" || attempts.Load() != 1 || cl.wsOff {
				t.Fatal(out, err, attempts.Load())
			}
		})
	}
}

func TestRequestWarmupDoesNotSendPastInputs(t *testing.T) {
	var count atomic.Int32
	srv := socketServer(t, func(n int, req Item) Item {
		if n != 1 {
			t.Error("continuation displaced")
		}
		switch count.Add(1) {
		case 1:
			if req["generate"] != false || obj.Compact(req["input"]) != "[]" {
				t.Error("warmup contained input")
			}
			return completed("prepared")
		case 2:
			if req["previous_response_id"] != "prepared" || len(req.Objects("input")) != 3 {
				t.Error("lost resumed history")
			}
		case 3:
			if req["previous_response_id"] != "generated" || len(req.Objects("input")) != 1 {
				t.Error("lost generated continuation")
			}
		default:
			t.Error("unexpected request")
		}
		return completed("generated", Assistant(config.Responses, "answer"))
	})
	cl, r := socketRequest(t, srv.URL)
	r.Items = append(r.Items, Assistant(config.Responses, "old answer"), User(config.Responses, []Item{Input("new question")}))
	warm := Warmup{Instructions: r.Prompt, Tools: r.Tools, Request: true}
	for range 2 {
		cl.Prewarm(t.Context(), r.Config, r.ID, 0, warm)
		advance(t, cl, &r)
	}
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
}

func TestCacheWarmupCancellation(t *testing.T) {
	var builds atomic.Int32
	var writes atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	srv := socketServer(t, func(n int, req Item) Item {
		if req["prompt_cache_options"] != nil {
			writes.Add(1)
		}
		return completed("generated", Assistant(config.Responses, "answer"))
	})
	cl, r := socketRequest(t, srv.URL)
	warm := Warmup{Instructions: r.Prompt, Tools: r.Tools, CacheContext: func() (string, error) {
		if builds.Add(1) == 1 {
			close(started)
			<-release
		}
		return "private context", nil
	}}
	cl.Prewarm(t.Context(), r.Config, r.ID, 0, warm)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("cache preparation did not start")
	}
	p := cl.pendingSocket
	cl.CancelPreconnect()
	close(release)
	select {
	case s := <-p.ready:
		if s != nil {
			t.Fatal("canceled socket was reused")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled socket did not close")
	}
	if cl.UseCachePrefix() {
		t.Fatal("clearing a draft changed the next turn")
	}
	cl.nextPreconnect = time.Time{} // Simulate typing again after the dial cooldown.
	cl.Prewarm(t.Context(), r.Config, r.ID, 0, warm)
	advance(t, cl, &r)
	if builds.Load() != 1 || writes.Load() != 0 {
		t.Fatal("sent or repeated an abandoned warmup")
	}
}

func TestSubmitBeforeCacheContextIsReady(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := socketServer(t, func(n int, req Item) Item {
		if n != 1 || req["prompt_cache_options"] != nil || len(req.Objects("input")) != 1 || Text(req.Objects("input")[0]["content"]) != "hello" {
			t.Error("sent a late cache write or lost the handshake")
		}
		return completed("generated", Assistant(config.Responses, "answer"))
	})
	cl, r := socketRequest(t, srv.URL)
	cl.Prewarm(t.Context(), r.Config, r.ID, 0, Warmup{Instructions: r.Prompt, Tools: r.Tools, CacheContext: func() (string, error) {
		close(started)
		<-release
		return "not ready in time", nil
	}})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("cache preparation did not start")
	}
	use := cl.UseCachePrefix()
	close(release)
	if use {
		t.Fatal("prematurely split the actual question")
	}
	advance(t, cl, &r)
}

func TestCacheWarmupContextError(t *testing.T) {
	srv := socketServer(t, func(n int, req Item) Item {
		if req["prompt_cache_options"] != nil || n == 1 {
			t.Error("sent a request with unavailable initial context")
		}
		return completed("generated", Assistant(config.Responses, "answer"))
	})
	cl, r := socketRequest(t, srv.URL)
	r.Config.GlobalAgentsPath = t.TempDir() + "/missing"
	cl.Prewarm(t.Context(), r.Config, r.ID, 0, Warmup{Instructions: r.Prompt, Tools: r.Tools, CacheContext: func() (string, error) {
		return config.ContextBlock(r.Config, "")
	}})
	select {
	case s := <-cl.pendingSocket.ready:
		if s != nil || cl.UseCachePrefix() {
			t.Fatal("accepted an incomplete cache prefix")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("failed warmup did not stop")
	}
	r.Config.GlobalAgentsPath = ""
	advance(t, cl, &r)
}
