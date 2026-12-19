package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
	"gohand/internal/obj"
)

// Steering only forwards messages; the caller owns the inbox. Entries are
// consumed only after a response.created acknowledges the continuation.
type Steering struct {
	mu   sync.Mutex
	send func(string) bool
}

func (s *Steering) Send(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.send != nil && s.send(text)
}

func (s *Steering) set(send func(string) bool) { s.mu.Lock(); defer s.mu.Unlock(); s.send = send }

var errUpgrade = errors.New("WebSocket mode refused")
var wsModel = regexp.MustCompile(`^gpt-([6-9]|\d{2,})([.\-]|$)`)

func (cl *Client) useWS(r Request) bool {
	if !r.Steerable || cl.wsOff || r.Config.Provider != config.Responses {
		return false
	}
	switch r.Config.Steering {
	case true, "on":
		return true
	case false, "off":
		return false
	}
	return host(r.Config.Base) == "api.openai.com" && wsModel.MatchString(strings.ToLower(config.BaseModel(r.Config.Model)))
}

func (cl *Client) fallback(detail string) {
	cl.wsOff = true
	cl.Listen.emit("transport_fallback", Item{"message": "Falling back from WebSockets to HTTPS transport.", "detail": detail})
}

func (cl *Client) socket(ctx context.Context, r Request, endpoint string, headers http.Header, body Item) (Result, error) {
	create := body.Without("stream", "background")
	create["type"] = "response.create"
	payload, err := obj.JSON(create, "")
	if err != nil {
		return Result{}, err
	}
	dialer := *websocket.DefaultDialer
	// Like the reference client, send response.create as one text frame,
	// even when a long conversation exceeds Gorilla's 4 KiB default.
	dialer.WriteBufferSize = len(payload) + 1
	dialer.HandshakeTimeout = min(30*time.Second, idle(r.Config))
	ws, resp, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(endpoint, "http"), headers)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			s := resp.StatusCode
			if s == 401 || s == 429 || s >= 500 {
				return Result{}, statusError(resp)
			}
			return Result{}, fmt.Errorf("%w (HTTP %d).", errUpgrade, s)
		}
		return Result{}, fmt.Errorf("%w: %v", errUpgrade, err)
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	ws.SetReadLimit(128 << 20)
	var pending, accepted, early, consumed []string
	var output, earlier []Item
	var last Item
	var id string
	steer := func(t string) bool {
		if id == "" {
			early = append(early, t)
			return true
		}
		ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if ws.WriteJSON(Item{"type": "response.steer", "previous_response_id": id, "input": t}) != nil {
			return false
		}
		pending = append(pending, t)
		return true
	}
	cl.Steering.set(steer)
	defer cl.Steering.set(nil)
	ws.SetWriteDeadline(time.Now().Add(idle(r.Config)))
	if err := ws.WriteMessage(websocket.TextMessage, payload); err != nil {
		return Result{}, err
	}
	stream := responseStream{listener: cl.Listen}
	active := true
	for {
		ws.SetReadDeadline(time.Now().Add(idle(r.Config)))
		var d Item
		if err := ws.ReadJSON(&d); err != nil {
			return Result{}, fmt.Errorf("WebSocket: %w", io.ErrUnexpectedEOF)
		}
		kind := d.String("type")
		if kind == "response.steer.accepted" || kind == "response.steer.failed" {
			cl.Steering.mu.Lock()
			if len(pending) > 0 {
				if kind == "response.steer.accepted" {
					accepted = append(accepted, pending[0])
				}
				pending = pending[1:]
			}
			cl.Steering.mu.Unlock()
		} else {
			if kind == "response.created" {
				cl.Steering.mu.Lock()
				if id != "" {
					for _, text := range accepted {
						output = append(output, User(config.Responses, []Item{Input(text)}))
					}
					consumed = append(consumed, accepted...)
					accepted = nil
				}
				id = d.Get("response").String("id")
				for _, text := range early {
					steer(text)
				}
				early = nil
				cl.Steering.mu.Unlock()
				active = true
			}
			final, err := stream.feed(kind, d)
			if err != nil {
				return Result{}, err
			}
			if final != nil {
				if last != nil {
					earlier = append(earlier, responseUsage(last))
				}
				last = final
				output = append(output, last.Objects("output")...)
				active = false
			}
		}
		if active {
			continue
		}
		calls := false
		for _, it := range last.Objects("output") {
			if it.String("type") == "function_call" {
				calls = true
				break
			}
		}
		cl.Steering.mu.Lock()
		done := calls || len(pending)+len(accepted) == 0
		if done {
			cl.Steering.send = nil
		}
		cl.Steering.mu.Unlock()
		if done {
			break
		}
	}
	result := digest(r.Config, last.With(Item{"output": output}))
	result.Steered = consumed
	result.Earlier = earlier
	return result, nil
}

// Active is true once messages may already have reached the server. They
// cannot safely be offered for retraction, even before acknowledgement.
func (s *Steering) Active() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.send != nil }
