package model

import (
	"context"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
)

// The client owner starts or cancels an attempt between calls. The dialer
// owns the socket until an unbuffered handoff; it never touches the client,
// request body, steering, deadline, trace, or UI.
type preconnection struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan *socketSession
}

// Preconnect starts only a WebSocket handshake. It takes no draft, prompt,
// tool definitions or transcript. A healthy continuation is more valuable.
func (cl *Client) Preconnect(ctx context.Context, c config.Config, id string, historyBytes int) {
	if p := cl.pendingSocket; p != nil && p.ctx.Err() == nil {
		return
	}
	if s := cl.idleSocket; s != nil {
		select {
		case <-s.done:
		default:
			if time.Now().Before(s.expires) {
				return
			}
		}
		cl.Close()
	}
	if time.Now().Before(cl.nextPreconnect) || ctx.Err() != nil || !cl.useWS(Request{Config: c, Steerable: true}) || c.Check() != nil {
		return
	}
	// Don't redial on every keystroke if offline. Bound the speculative
	// buffer; an oversized real message can still use the normal dial path.
	cl.nextPreconnect = time.Now().Add(10 * time.Second)
	ctx, cancel := context.WithTimeout(ctx, min(idle(c), time.Minute))
	p := &preconnection{ctx: ctx, cancel: cancel, ready: make(chan *socketSession)}
	cl.pendingSocket = p
	go func() {
		defer cancel()
		defer close(p.ready)
		token, kind, ok := auth.CachedToken(c)
		if !ok || ctx.Err() != nil {
			return
		}
		endpoint, headers := requestTarget(c, id, token)
		key := socketKey{socketScope: handshakeScope(endpoint, id, kind, headers)}
		size := min(historyBytes, 8<<20) + (128 << 10)
		s, err := dialSocket(ctx, key, headers, min(idle(c), 5*time.Second), size)
		if err != nil {
			return
		}
		select {
		case p.ready <- s:
			return
		case <-ctx.Done():
		case <-s.events: // peer closed or sent data before a request
		}
		s.close()
	}()
}

// CancelPreconnect never closes a completed turn's continuation.
func (cl *Client) CancelPreconnect() {
	if p := cl.pendingSocket; p != nil {
		cl.pendingSocket = nil
		p.cancel()
	}
}

func (cl *Client) takePreconnect(ctx context.Context, key socketKey) *socketSession {
	p := cl.pendingSocket
	defer cl.CancelPreconnect()
	// Enter can race a nearly finished handshake. Never let a stalled
	// speculative dial hold up the normal connection and retry policy.
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case s := <-p.ready:
		if s == nil {
			return nil
		}
		if s.key.socketScope != key.socketScope || ctx.Err() != nil {
			s.close()
			return nil
		}
		select {
		case <-s.events: // Not a clean boundary for the first request.
			s.close()
			return nil
		default:
		}
		cl.nextPreconnect = time.Time{}
		s.key = key
		return s
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil
}
