package model

import (
	"context"
	"sync/atomic"
	"time"

	"gohand/internal/auth"
	"gohand/internal/config"
)

// The client owner starts or cancels an attempt between calls. The dialer
// owns the socket until an unbuffered handoff; it never touches the client,
// active request, steering, deadline, trace, or UI.
type preconnection struct {
	ctx        context.Context
	cancel     context.CancelFunc
	ready      chan *socketSession
	usage      Item // published to the owner only through ready
	cacheState atomic.Uint32
}

// Preconnect starts only a WebSocket handshake. It takes no draft, prompt,
// tool definitions or transcript. A healthy continuation is more valuable.
func (cl *Client) Preconnect(ctx context.Context, c config.Config, id string, historyBytes int) {
	cl.Prewarm(ctx, c, id, historyBytes, Warmup{})
}

// Prewarm can prepare request state and/or the initial prompt cache.
// A zero Warmup is strictly handshake-only.
func (cl *Client) Prewarm(ctx context.Context, c config.Config, id string, historyBytes int, warm Warmup) {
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
	// Never repeat a potentially billable attempt, even if a draft was cleared.
	if warm.CacheContext != nil {
		if cl.cacheScheduled || !c.Cache || c.MaxCost != nil || !wsModel.MatchString(config.BaseModel(c.Model)) {
			warm.CacheContext = nil
		} else {
			cl.cacheScheduled = true
		}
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
		if warm.Request || warm.CacheContext != nil {
			stop := context.AfterFunc(ctx, s.close)
			ok := p.prepare(s, c, warm)
			if !stop() || !ok || ctx.Err() != nil {
				s.close()
				return
			}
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

const (
	cacheUndecided uint32 = iota
	cacheStarted
	cacheSkipped
)

// UseCachePrefix decides the initial message boundary at submission. If
// Enter beats context assembly, skip the late write: the generated request
// won't have the matching message boundary and could not reuse it.
func (cl *Client) UseCachePrefix() bool {
	p := cl.pendingSocket
	if p == nil || p.ctx.Err() != nil {
		return false
	}
	p.cacheState.CompareAndSwap(cacheUndecided, cacheSkipped)
	return p.cacheState.Load() == cacheStarted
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
		// An unused handshake can adopt new settings. Once we have sent
		// anything, require a match including instructions and tool schemas.
		if ctx.Err() != nil || s.key != key && s.key != (socketKey{socketScope: key.socketScope}) {
			s.close()
			return nil
		}
		select {
		case <-s.events: // Not a clean boundary for the first request.
			s.close()
			return nil
		default:
		}
		if p.usage.Int("input_tokens") > 0 {
			cl.Listen.emit("prompt_cache_prewarm", p.usage)
		}
		cl.nextPreconnect = time.Time{}
		s.key = key
		return s
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil
}
