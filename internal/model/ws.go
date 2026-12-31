package model

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"gohand/internal/config"
)

// A Steer carries the same prepared image parts as a normal user message.
// ID is local to the inbox. It never goes to the provider.
type Steer struct {
	ID     int
	Text   string
	Images []Item
}

func (m Steer) user() Item {
	return User(config.Responses, append([]Item{Input(m.Text)}, m.Images...))
}

func (m Steer) input(r Request) any {
	if len(m.Images) == 0 {
		return m.Text
	}
	return outgoing(r.Config, r.Home, []Item{m.user()}, nil)
}

// Only the exchange goroutine writes to the socket. Never block the terminal
// on encoding or uploading images. Anything not forwarded stays in the inbox.
type Steering struct {
	mu  sync.Mutex
	out chan<- Steer
}

func (s *Steering) Send(m Steer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.out <- m:
		return true
	default:
		return false
	}
}

func (s *Steering) set(out chan<- Steer) { s.mu.Lock(); defer s.mu.Unlock(); s.out = out }

// A server can reject an already accepted steer by ID until the successor
// starts. The local inbox remains authoritative until that commit point.
type acceptedSteer struct {
	message Steer
	id      string
}

var errUpgrade = errors.New("WebSocket mode refused")

func (cl *Client) useWS(r Request) bool {
	if !r.Steerable || cl.wsOff.matches(r.Config) || r.Config.Provider != config.Responses {
		return false
	}
	switch r.Config.Steering {
	case true, "on":
		return true
	case false, "off":
		return false
	}
	return host(r.Config.Base) == "api.openai.com" && r.Config.SupportsSteering()
}

func (cl *Client) fallback(c config.Config, detail string) {
	cl.wsOff = new(route(c))
	cl.Listen.emit("transport_fallback", Item{"message": "Falling back from WebSockets to HTTPS transport.", "detail": detail})
}

func (cl *Client) exchange(r Request, s *socketSession, payload []byte) (result Result, err error) {
	ws := s.conn
	s.previous = ""
	var steered bool
	var pending []Steer
	var accepted []acceptedSteer
	var consumed []int
	var output, earlier []Item
	var last Item
	var id string
	out := make(chan Steer, 16)
	cl.Steering.set(out)
	defer func() {
		// Close forwarding before releasing the inbox, even on a transparent reconnect.
		cl.Steering.set(nil)
		if r.OnSteerFailed != nil {
			r.OnSteerFailed(0)
		}
	}()
	ws.SetWriteDeadline(time.Now().Add(idle(r.Config)))
	if err := ws.WriteMessage(websocket.TextMessage, payload); err != nil {
		return Result{}, errIdleDisconnect
	}
	// A successor can fail after its parent has completed. Keep the
	// charges without returning any output from the abandoned exchange.
	defer func() {
		if err != nil && last != nil {
			result.Earlier = append(earlier, responseUsage(last))
		}
	}()
	stream := responseStream{listener: cl.Listen, websocket: true}
	active := true
	started := false
	timeout := idle(r.Config)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		var d Item
		var ok bool
		// Hold early submissions until response.created supplies an ID. Don't
		// send to a completed parent while waiting for its successor.
		var send <-chan Steer
		if active && id != "" {
			send = out
		}
		select {
		case m := <-send:
			steered = true
			ws.SetWriteDeadline(time.Now().Add(min(timeout, 30*time.Second)))
			if err := ws.WriteJSON(Item{"type": "response.steer", "previous_response_id": id, "input": m.input(r)}); err != nil {
				// The reader may still deliver the original response. Don't try
				// to reuse a WebSocket after a failed write.
				cl.Steering.set(nil)
				out = nil
			} else {
				pending = append(pending, m)
			}
			continue
		case d, ok = <-s.events:
			if !ok {
				if !started {
					return Result{}, errIdleDisconnect
				}
				return Result{}, fmt.Errorf("WebSocket: %w", io.ErrUnexpectedEOF)
			}
			if d == nil {
				return Result{}, errMalformed
			}
		case <-timer.C:
			return Result{}, errStalled
		}
		timer.Reset(timeout)
		kind := d.String("type")
		switch kind {
		case "response.steer.accepted":
			if len(pending) != 0 {
				accepted = append(accepted, acceptedSteer{pending[0], d.Get("steer").String("id")})
				pending = pending[1:]
			}
		case "response.steer.failed":
			// A rejection before acceptance has no server ID. A later one
			// names the exact accepted submission, not the next pending one.
			var failed Steer
			if steerID := d.Get("steer").String("id"); steerID != "" {
				i := slices.IndexFunc(accepted, func(a acceptedSteer) bool { return a.id == steerID })
				if i < 0 {
					continue
				}
				failed = accepted[i].message
				accepted = slices.Delete(accepted, i, i+1)
			} else if len(pending) != 0 {
				failed, pending = pending[0], pending[1:]
			} else {
				continue
			}
			if r.OnSteerFailed != nil {
				r.OnSteerFailed(failed.ID)
			}
		default:
			if kind == "response.created" {
				for _, a := range accepted {
					output = append(output, a.message.user())
					consumed = append(consumed, a.message.ID)
					if r.OnSteer != nil {
						r.OnSteer(a.message)
					}
				}
				accepted = nil
				id = d.Get("response").String("id")
				active = true
			}
			final, err := stream.feed(kind, d)
			if err != nil {
				if !started && lostContinuation(err) {
					return Result{}, fmt.Errorf("%w: %w", errIdleDisconnect, err)
				}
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
		started = true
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
		if calls || len(pending)+len(accepted) == 0 {
			break
		}
	}
	result = r.digest(cl.Kind == "chatgpt", last.With(Item{"output": output}))
	result.Steered = consumed
	result.Earlier = earlier
	// A queued steer may still have acknowledgments or an implicit
	// continuation in flight when a tool call ends the response. Leave
	// unconsumed input in the caller's inbox and retire that connection.
	// A discarded call or reasoning item is not in the local prefix.
	discarded := len(result.Items) != len(output)
	if !steered && !discarded && !result.Refused && result.Status == "completed" && len(result.Items) > 0 {
		s.previous = last.String("id")
		if s.previous == "" {
			s.previous = id
		}
	}
	return result, nil
}

// Active is true once messages may already have reached the server. They
// cannot safely be offered for retraction, even before acknowledgement.
func (s *Steering) Active() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.out != nil }
