package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"gohand/internal/files"
	"gohand/internal/obj"
)

// A client has one conversation owner and at most one idle socket. Only the
// active exchange writes to the socket, including queued steers. An ID is
// never valid on another connection (including after a credential refresh).
type socketSession struct {
	conn      *websocket.Conn
	events    chan Item
	done      chan struct{}
	close     func()
	key       socketKey
	expires   time.Time
	timer     *time.Timer
	capacity  int
	previous  string
	count     int
	prefix    []byte
	snapshots map[string]files.Version
}

// An unused socket is bound to the handshake only. Once we send a request,
// also require the exact request settings before continuing its response.
type socketScope struct {
	endpoint, session, kind, sessionHeader string
	auth                                   [sha256.Size]byte
}

func handshakeScope(endpoint, id, kind string, headers http.Header) socketScope {
	return socketScope{endpoint: endpoint, session: id, kind: kind, sessionHeader: headers.Get("session_id"),
		auth: sha256.Sum256([]byte(headers.Get("Authorization")))}
}

type socketKey struct {
	socketScope
	imageLimit    int
	keepReasoning bool
	settings      [sha256.Size]byte
}

// Close releases idle and speculative connections. The owner calls it between requests;
// cancelling the request context interrupts an in-flight exchange instead.
func (cl *Client) Close() {
	cl.CancelPreconnect()
	if s := cl.idleSocket; s != nil {
		cl.idleSocket = nil
		s.timer.Stop()
		s.close()
	}
}

func (cl *Client) takeSocket(key socketKey) *socketSession {
	s := cl.idleSocket
	cl.idleSocket = nil
	if s == nil {
		return nil
	}
	if s.timer.Stop() && s.key == key && time.Now().Before(s.expires) {
		select {
		case <-s.events: // Closed or unsolicited data, not a clean boundary.
		default:
			return s
		}
	}
	s.close()
	return nil
}

// Drop the connection and its write buffer even if the client stays idle.
// The owner can only reuse conn if it stops the timer; the reader holds its
// own reference until close interrupts it.
func (s *socketSession) expire() {
	s.conn = nil
	s.close()
}

// Only pool writers of exactly one size. A larger first frame gets its
// own connection-local buffer and must not receive a smaller pooled one.
const pooledWriteSize = 1 << 20

// Keep at most one spare buffer across sockets. The exchange moves
// between goroutines and cores; a per-P sync.Pool can allocate a new
// megabyte on a small follow-up after the reader wakes up the writer.
type writerPool chan any

func (p writerPool) Get() any {
	select {
	case b := <-p:
		return b
	default:
		return nil
	}
}
func (p writerPool) Put(b any) {
	select {
	case p <- b:
	default:
	}
}

var socketWriters = make(writerPool, 1)

func dialSocket(ctx context.Context, key socketKey, headers http.Header, timeout time.Duration, size int) (*socketSession, error) {
	dialer := *websocket.DefaultDialer
	// Leave room for tool results and send response.create as one frame,
	// including a large initial transcript. Grow by reconnecting if needed.
	dialer.WriteBufferSize = max(pooledWriteSize, size+1)
	if dialer.WriteBufferSize == pooledWriteSize {
		dialer.WriteBufferPool = socketWriters
	} else {
		dialer.WriteBufferSize += 256 << 10
	}
	dialer.HandshakeTimeout = min(30*time.Second, timeout)
	// Gorilla applies the deadline but a cancelled context alone doesn't
	// interrupt a blocked HTTP upgrade after the TCP connection is open.
	var stop func() bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		stop = context.AfterFunc(ctx, func() { info.Conn.Close() })
	}})
	ws, resp, err := dialer.DialContext(ctx, "ws"+strings.TrimPrefix(key.endpoint, "http"), headers)
	if stop != nil {
		stop()
	}
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			s := resp.StatusCode
			if s == 401 || s == 429 || s >= 500 {
				return nil, statusError(resp)
			}
			return nil, fmt.Errorf("%w (HTTP %d).", errUpgrade, s)
		}
		return nil, fmt.Errorf("%w: %v", errUpgrade, err)
	}
	ws.SetReadLimit(128 << 20)
	// OpenAI closes the connection after 60 minutes. Don't start a new
	// response on a connection about to expire.
	s := &socketSession{
		conn: ws, key: key, capacity: dialer.WriteBufferSize,
		expires: time.Now().Add(59 * time.Minute),
		events:  make(chan Item), done: make(chan struct{}),
	}
	s.close = sync.OnceFunc(func() { close(s.done); ws.Close() })
	go s.read(ws)
	return s, nil
}

// Gorilla handles pings and peer closes only while reading. Keep a single
// reader alive even while a tool runs, but never call the UI from it.
func (s *socketSession) read(ws *websocket.Conn) {
	defer close(s.events)
	defer s.close()
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		// A corrupt event is not a stale connection: it must go through
		// normal stream error handling, even on the first frame.
		var event Item
		if !utf8.Valid(data) || json.Unmarshal(data, &event) != nil {
			event = nil
		}
		select {
		case s.events <- event:
		case <-s.done:
			return
		}
	}
}

func (r Request) socketCreate(scope socketScope) (Item, socketKey, error) {
	body, reminder := r.responses(scope.kind == "chatgpt")
	create := body.Without("stream", "background", "input")
	create["type"] = "response.create"
	settings, err := obj.JSON(create, "")
	if err != nil {
		return nil, socketKey{}, err
	}
	key := socketKey{
		socketScope: scope, imageLimit: r.Config.ImageLimit, keepReasoning: r.Config.KeepReasoning,
		settings: sha256.Sum256(settings),
	}
	create["input"] = body["input"]
	if reminder != "" {
		create["instructions"] = r.Prompt + "\n\n" + reminder
	}
	return create, key, nil
}

// Only skip verified snapshots still present at the same file version. A
// changed or unavailable blob takes the normal full validation and replay path.
func (s *socketSession) unchanged(home string) bool {
	for hash, v := range s.snapshots {
		path, err := snapshotPath(home, hash)
		if err != nil || !v.Matches(path) {
			return false
		}
	}
	return true
}

// Hash the normalized input, not pointers into an editable transcript. Extend
// the same hash with the output the caller will append; no second copy of the
// conversation (or its images) needs to survive the request.
func (cl *Client) socket(ctx context.Context, r Request, endpoint string, headers http.Header) (Result, error) {
	plan := cl.Kind == "chatgpt"
	create, key, err := r.socketCreate(handshakeScope(endpoint, r.ID, cl.Kind, headers))
	if err != nil {
		return Result{}, err
	}
	input := create.Objects("input")
	s := cl.takeSocket(key)
	if s == nil && cl.pendingSocket != nil {
		s = cl.takePreconnect(ctx, key)
	}
	h := sha256.New()
	history := json.NewEncoder(h)
	history.SetEscapeHTML(false)
	for i, it := range input {
		if s != nil && i == s.count && bytes.Equal(s.prefix, h.Sum(nil)) && s.unchanged(r.Home) {
			create["previous_response_id"] = s.previous
		}
		if err := history.Encode(it); err != nil {
			if s != nil {
				s.close()
			}
			return Result{}, err
		}
	}
	for {
		var refs map[string]files.Version
		send := input
		if s != nil && create["previous_response_id"] != nil {
			refs = s.snapshots
			send = input[s.count:]
		} else {
			delete(create, "previous_response_id")
		}
		if refs == nil {
			refs = make(map[string]files.Version)
		}
		create["input"] = outgoing(r.Config, r.Home, send, refs)
		payload, err := obj.JSON(create, "")
		if err != nil {
			if s != nil {
				s.close()
			}
			return Result{}, err
		}
		reused := s != nil
		if reused && len(payload) >= s.capacity {
			s.close()
			s = nil
			continue
		}
		if !reused {
			s, err = dialSocket(ctx, key, headers, idle(r.Config), len(payload))
			if err != nil {
				return Result{}, err
			}
		}
		stop := context.AfterFunc(ctx, s.close)
		result, err := cl.traced(create, func() (Result, error) { return cl.exchange(r, s, payload) })
		if !stop() || ctx.Err() != nil {
			s.close()
			if err == nil {
				result.Earlier = append(result.Earlier, result.Usage)
			}
			return Result{Earlier: result.Earlier}, ctx.Err()
		}
		if err != nil {
			s.close()
			// At most one transparent reconnect. Never replay a partial stream
			// here: the ordinary retry and HTTPS fallback policy handles that.
			if reused && errors.Is(err, errIdleDisconnect) {
				s = nil
				continue
			}
			return result, err
		}
		if s.previous == "" {
			s.close()
			return result, nil
		}
		r.Items = result.Items
		output := r.responseInput(plan)
		for _, it := range output {
			if err := history.Encode(it); err != nil {
				s.close()
				return result, nil
			}
		}
		s.count = len(input) + len(output)
		s.prefix = h.Sum(nil)
		s.snapshots = refs
		s.timer = time.AfterFunc(min(idle(r.Config), time.Until(s.expires)), s.expire)
		cl.idleSocket = s
		return result, nil
	}
}

var errIdleDisconnect = fmt.Errorf("idle WebSocket closed: %w", io.ErrUnexpectedEOF)

func lostContinuation(err error) bool {
	var e *Failure
	return errors.As(err, &e) && (e.Code == "previous_response_not_found" || e.Code == "websocket_connection_limit_reached")
}
