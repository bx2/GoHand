package model

import (
	"crypto/sha256"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/obj"
)

// Warmup deliberately has no draft, attachments, transcript or turn callbacks.
// Only the separate cache opt-in may supply the initial environment block.
type Warmup struct {
	Instructions string
	Tools        []Item
	Request      bool
	CacheContext func() (string, error)
}

func (p *preconnection) prepare(s *socketSession, c config.Config, w Warmup) bool {
	r := Request{Config: c, ID: s.key.session, Prompt: w.Instructions, Tools: w.Tools}
	create, key, err := r.socketCreate(s.key.socketScope)
	if err != nil {
		return false
	}
	s.key = key
	// Cache writes and connection-local request state are distinct. Never
	// chain from a cache write: the submitted context can change before Enter.
	// A ChatGPT persistent turn adds a live clock to the instruction prefix.
	if w.CacheContext != nil && !(c.Persistent() && key.kind == "chatgpt") && p.cacheState.Load() == cacheUndecided {
		initial, err := w.CacheContext()
		if err != nil {
			return false
		}
		prefix := User(c.Provider, []Item{Input(initial)})
		if p.cacheState.CompareAndSwap(cacheUndecided, cacheStarted) {
			response := p.send(s, create.With(Item{
				"input": []Item{prefix}, "prompt_cache_options": Item{"prewarm": true},
			}))
			if response == nil {
				return false
			}
			p.usage = responseUsage(response)
		}
	}
	if w.Request {
		// This request has zero input items. Reuse its ID only on this
		// socket and send the entire real input, even on a resumed session.
		response := p.send(s, create.With(Item{"generate": false}))
		s.previous = response.String("id")
		if s.previous == "" {
			return false
		}
		s.prefix = sha256.New().Sum(nil)
	}
	return true
}

// Never enter the normal exchange loop for speculative frames: no tool
// previews, steering, retries or model output. Discard an uncertain socket.
func (p *preconnection) send(s *socketSession, create Item) Item {
	data, err := obj.JSON(create, "")
	if err != nil || p.ctx.Err() != nil || len(data) >= s.capacity {
		return nil
	}
	s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if s.conn.WriteMessage(websocket.TextMessage, data) != nil {
		return nil
	}
	for {
		select {
		case <-p.ctx.Done():
			return nil
		case event := <-s.events:
			switch event.String("type") {
			case "response.created", "response.in_progress", "response.queued":
				continue
			case "response.completed":
				r := event.Get("response")
				if r.String("status") == "completed" && len(r.Objects("output")) == 0 && r["error"] == nil {
					return r
				}
			}
			return nil
		}
	}
}
